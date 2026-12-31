package bind

import (
	"context"
	"encoding/binary"
	"reflect"
	"strings"

	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/event"
	"github.com/pkg/errors"
)

// SignerFn is a signer function callback when a contract requires a method to
// sign the transaction before submission.
type SignerFn func(common.Address, *types.UnsignedTransaction) (*types.UnsignedTransaction, error)

// CallOpts is the collection of options to fine tune a contract call request.
type CallOpts struct {
	Pending     bool            // Whether to operate on the pending state or the last known one
	From        *types.Address  // Optional the sender address, otherwise the first account is used
	EpochNumber *types.Epoch    // Optional the block number on which the call should be performed
	Context     context.Context // Network context to support cancellation and timeouts (nil = no timeout)
}

type TransactOpts = types.ContractMethodSendOption

// FilterOpts is the collection of options to fine tune filtering for events
// within a bound contract.
type FilterOpts struct {
	Start *types.Epoch // Start of the queried range
	End   *types.Epoch // End of the range (nil = latest)

	// Context context.Context // Network context to support cancellation and timeouts (nil = no timeout)
}

// WatchOpts is the collection of options to fine tune subscribing for events
// within a bound contract.
type WatchOpts struct {
	Start *types.Epoch // Start of the queried range (nil = latest)
	// Context context.Context // Network context to support cancellation and timeouts (nil = no timeout)
}

// BoundContract is the base wrapper object that reflects a contract on the
// Ethereum network. It contains a collection of methods that are used by the
// higher level contract bindings to operate.
type BoundContract struct {
	address    types.Address      // Deployment address of the contract on the Ethereum blockchain
	abi        abi.ABI            // Reflect based ABI to access the correct Ethereum methods
	caller     ContractCaller     // Read interface to interact with the blockchain
	transactor ContractTransactor // Write interface to interact with the blockchain
	filterer   ContractFilterer   // Event filtering to interact with the blockchain
}

// NewBoundContract creates a low level contract interface through which calls
// and transactions may be made through.
func NewBoundContract(address types.Address, abi abi.ABI, caller ContractCaller, transactor ContractTransactor, filterer ContractFilterer) *BoundContract {
	return &BoundContract{
		address:    address,
		abi:        abi,
		caller:     caller,
		transactor: transactor,
		filterer:   filterer,
	}
}

// DeployContract deploys a contract onto the Ethereum blockchain and binds the
// deployment address with a Go wrapper.
//
// The address is calculated by the sender, nonce and data of the transaction, and it has no code until the transaction
// is executed successfully. So wait for the receipt before invoking the returned contract.
func DeployContract(opts *TransactOpts, abi abi.ABI, bytecode []byte, backend ContractBackend, params ...interface{}) (*types.UnsignedTransaction, *types.Hash, *BoundContract, error) {
	input, err := abi.Pack("", params...)
	if err != nil {
		return nil, nil, nil, err
	}

	utx, err := completeTransaction(backend, opts, nil, append(bytecode, input...))
	if err != nil {
		return nil, nil, nil, err
	}
	// check before sending, otherwise the address of the deployed contract is unknown
	if utx.From == nil || utx.Nonce == nil {
		return nil, nil, nil, errors.New("failed to calculate contract address, the sender or nonce is not completed by backend")
	}
	if !utx.Nonce.ToInt().IsUint64() {
		return nil, nil, nil, errors.Errorf("failed to calculate contract address, nonce %v exceeds uint64", utx.Nonce.ToInt())
	}
	address := CreateAddress(*utx.From, utx.Nonce.ToInt().Uint64(), utx.Data)

	hash, err := backend.SendTransaction(*utx)
	if err != nil {
		return nil, nil, nil, err
	}

	return utx, &hash, NewBoundContract(address, abi, backend, backend, backend), nil
}

// LinkLibrary replaces the placeholders of a library in the hex encoded bytecode with the address of
// the deployed library. The pattern is the hash part of the placeholder, which looks like "__$pattern$__".
func LinkLibrary(bytecode string, pattern string, library types.Address) (string, error) {
	if library.GetAddressType() != cfxaddress.AddressTypeContract {
		return "", errors.Errorf("library address %v is not a contract address", library.String())
	}

	placeholder := "__$" + pattern + "$__"
	if !strings.Contains(bytecode, placeholder) {
		return "", errors.Errorf("library placeholder %v not found in bytecode", placeholder)
	}
	return strings.ReplaceAll(bytecode, placeholder, strings.TrimPrefix(library.GetHexAddress(), "0x")), nil
}

// DecodeBytecode decodes the hex encoded bytecode, and returns error if it's invalid,
// for example it contains the placeholders of libraries which are not linked.
func DecodeBytecode(bytecode string) ([]byte, error) {
	if i := strings.Index(bytecode, "__$"); i >= 0 {
		return nil, errors.Errorf("bytecode contains unlinked library placeholder at position %v", i)
	}
	decoded, err := hexutil.Decode(bytecode)
	return decoded, errors.Wrap(err, "invalid bytecode")
}

// CreateAddress calculates the address of the contract which is deployed by a transaction of the sender in core space.
// The initBytecode is the data of the transaction, including the encoded constructor params.
//
// It's keccak256(0x00 ++ sender ++ nonce ++ keccak256(initBytecode))[12:], of which the first 4 bits are replaced by
// the contract type 0x8, and the nonce is encoded to 32 bytes in little endian.
func CreateAddress(sender cfxaddress.Address, nonce uint64, initBytecode []byte) cfxaddress.Address {
	nonceBytes := make([]byte, 32)
	binary.LittleEndian.PutUint64(nonceBytes, nonce)

	hash := crypto.Keccak256([]byte{0}, sender.MustGetCommonAddress().Bytes(), nonceBytes, crypto.Keccak256(initBytecode))
	address := common.BytesToAddress(hash[12:])
	address[0] = address[0]&0x0f | 0x80
	return cfxaddress.MustNewFromCommon(address, sender.GetNetworkID())
}

// Call invokes the (constant) contract method with params as input values and
// sets the output to result. The result type might be a single field for simple
// returns, a slice of interfaces for anonymous returns and a struct for named
// returns.
func (c *BoundContract) Call(opts *CallOpts, results *[]interface{}, method string, params ...interface{}) error {
	// Don't crash on a lazy user
	if opts == nil {
		opts = new(CallOpts)
	}
	if results == nil {
		results = new([]interface{})
	}
	// Pack the input, call and unpack the results
	input, err := c.abi.Pack(method, params...)
	inputStr := hexutil.Bytes(input).String()
	if err != nil {
		return err
	}

	var (
		msg    = types.CallRequest{From: opts.From, To: &c.address, Data: &inputStr}
		code   []byte
		output []byte
	)

	output, err = c.caller.Call(msg, types.NewEpochOrBlockHashWithEpoch(opts.EpochNumber))
	if err != nil {
		return err
	}
	if len(output) == 0 {
		// Make sure we have a contract to operate on, and bail out otherwise.
		if code, err = c.caller.GetCode(c.address, types.NewEpochOrBlockHashWithEpoch(opts.EpochNumber)); err != nil {
			return err
		} else if len(code) == 0 {
			return ErrNoCode
		}
	}

	if len(*results) == 0 {
		res, err := c.abi.Unpack(method, output)
		*results = res
		return err
	}
	res := *results
	return c.abi.UnpackIntoInterface(res[0], method, output)
}

// GenRequest creates a call request of the contract method.
//
// Deprecated: the error of packing params is ignored, in which case the data of the returned request is empty.
// Use GenRequestWithError instead.
func (c *BoundContract) GenRequest(opts *CallOpts, method string, params ...interface{}) types.CallRequest {
	input, _ := c.abi.Pack(method, params...)
	return c.newCallRequest(opts, input)
}

// GenRequestWithError creates a call request of the contract method, and returns error if failed to pack params.
func (c *BoundContract) GenRequestWithError(opts *CallOpts, method string, params ...interface{}) (types.CallRequest, error) {
	input, err := c.packMethod(method, params...)
	if err != nil {
		return types.CallRequest{}, err
	}
	return c.newCallRequest(opts, input), nil
}

// packMethod packs the params of the contract method. The empty name is rejected because abi.Pack regards it as the
// constructor and returns the data without method selector.
func (c *BoundContract) packMethod(method string, params ...interface{}) ([]byte, error) {
	if method == "" {
		return nil, errors.New("method name is empty")
	}
	input, err := c.abi.Pack(method, params...)
	return input, errors.Wrapf(err, "failed to pack params of method %v", method)
}

func (c *BoundContract) newCallRequest(opts *CallOpts, input []byte) types.CallRequest {
	// Don't crash on a lazy user
	if opts == nil {
		opts = new(CallOpts)
	}
	inputStr := hexutil.Bytes(input).String()

	msg := types.CallRequest{From: opts.From, To: &c.address, Data: &inputStr}
	return msg
}

func (c *BoundContract) DecodeOutput(results *[]interface{}, output []byte, method string) error {
	if len(*results) == 0 {
		res, err := c.abi.Unpack(method, output)
		*results = res
		return err
	}
	res := *results
	return c.abi.UnpackIntoInterface(res[0], method, output)
}

// Transact invokes the (paid) contract method with params as input values.
func (c *BoundContract) Transact(opts *TransactOpts, method string, params ...interface{}) (*types.UnsignedTransaction, *types.Hash, error) {
	// Otherwise pack up the parameters and invoke the contract
	input, err := c.abi.Pack(method, params...)
	if err != nil {
		return nil, nil, err
	}
	// todo(rjl493456442) check the method is payable or not,
	// reject invalid transaction at the first place
	return c.transact(opts, input)
}

// RawTransact initiates a transaction with the given raw calldata as the input.
// It's usually used to initiate transactions for invoking **Fallback** function.
func (c *BoundContract) RawTransact(opts *TransactOpts, calldata []byte) (*types.UnsignedTransaction, *types.Hash, error) {
	// todo(rjl493456442) check the method is payable or not,
	// reject invalid transaction at the first place
	return c.transact(opts, calldata)
}

// Transfer initiates a plain transaction to move funds to the contract, calling
// its default method if one is available.
func (c *BoundContract) Transfer(opts *TransactOpts) (*types.UnsignedTransaction, *types.Hash, error) {
	// todo(rjl493456442) check the payable fallback or receive is defined
	// or not, reject invalid transaction at the first place
	return c.transact(opts, nil)
}

// checkAddress returns error if the contract is bound to the zero address, to which the value of transactions is lost.
func (c *BoundContract) checkAddress() error {
	address, _, err := c.address.ToCommon()
	if err != nil {
		return errors.Wrap(err, "invalid contract address")
	}
	if address == (common.Address{}) {
		return ErrZeroAddress
	}
	return nil
}

func (c *BoundContract) transact(opts *TransactOpts, input []byte) (*types.UnsignedTransaction, *types.Hash, error) {
	if err := c.checkAddress(); err != nil {
		return nil, nil, err
	}

	utx, err := completeTransaction(c.transactor, opts, &c.address, input)
	if err != nil {
		return nil, nil, err
	}

	hash, err := c.transactor.SendTransaction(*utx)
	if err != nil {
		return nil, nil, err
	}

	return utx, &hash, nil
}

// completeTransaction creates a transaction of which the missing fields are completed by the transactor.
func completeTransaction(transactor ContractTransactor, opts *TransactOpts, contract *types.Address, input []byte) (*types.UnsignedTransaction, error) {
	utxBase := opts
	if opts == nil {
		utxBase = &TransactOpts{}
	}
	utx := types.UnsignedTransaction{
		UnsignedTransactionBase: types.UnsignedTransactionBase(*utxBase),
		To:                      contract,
		Data:                    types.NewBytes(input),
	}

	if err := transactor.ApplyUnsignedTransactionDefault(&utx); err != nil {
		return nil, errors.Wrap(err, "failed to complete transaction")
	}
	return &utx, nil
}

// GenUnsignedTransaction creates an unsigned transaction which invokes the contract method.
//
// Deprecated: the error of packing params is ignored, in which case the returned transaction has empty data but still
// carries the value, so sending it is a plain transfer to the contract. Use GenUnsignedTransactionWithError instead.
func (c *BoundContract) GenUnsignedTransaction(opts *TransactOpts, method string, params ...interface{}) types.UnsignedTransaction {
	input, _ := c.abi.Pack(method, params...)
	return c.newUnsignedTransaction(opts, input)
}

// GenUnsignedTransactionWithError creates an unsigned transaction which invokes the contract method,
// and returns error if failed to pack params or the contract is bound to the zero address.
func (c *BoundContract) GenUnsignedTransactionWithError(opts *TransactOpts, method string, params ...interface{}) (types.UnsignedTransaction, error) {
	if err := c.checkAddress(); err != nil {
		return types.UnsignedTransaction{}, err
	}
	input, err := c.packMethod(method, params...)
	if err != nil {
		return types.UnsignedTransaction{}, err
	}
	return c.newUnsignedTransaction(opts, input), nil
}

func (c *BoundContract) newUnsignedTransaction(opts *TransactOpts, input []byte) types.UnsignedTransaction {
	utxBase := opts
	if opts == nil {
		utxBase = &TransactOpts{}
	}

	return types.UnsignedTransaction{
		UnsignedTransactionBase: types.UnsignedTransactionBase(*utxBase),
		To:                      &c.address,
		Data:                    types.NewBytes(input),
	}
}

// FilterLogs filters contract logs for past blocks, returning the necessary
// channels to construct a strongly typed bound iterator on top of them.
func (c *BoundContract) FilterLogs(opts *FilterOpts, name string, query ...[]interface{}) (chan types.Log, error) {
	// Don't crash on a lazy user
	if opts == nil {
		opts = new(FilterOpts)
	}
	// Append the event selector to the query parameters and construct the topic set
	query = append([][]interface{}{{c.abi.Events[name].ID}}, query...)

	topics, err := abi.MakeTopics(query...)
	if err != nil {
		return nil, err
	}

	config := types.LogFilter{
		Address:   []types.Address{c.address},
		Topics:    converHashesListToCfx(topics),
		FromEpoch: opts.Start,
	}
	if opts.End != nil {
		config.ToEpoch = opts.End
	}
	/* TODO(karalabe): Replace the rest of the method below with this when supported
	sub, err := c.filterer.SubscribeFilterLogs(ensureContext(opts.Context), config, logs)
	*/
	buff, err := c.filterer.GetLogs(config)
	if err != nil {
		return nil, err
	}

	// The caller can't receive until the channel is returned, so the channel must be able to hold all logs
	logs := make(chan types.Log, len(buff))
	for _, log := range buff {
		logs <- log
	}

	return logs, nil
}

// WatchLogs filters subscribes to contract logs for future blocks, returning a
// subscription object that can be used to tear down the watcher.
func (c *BoundContract) WatchLogs(opts *WatchOpts, name string, query ...[]interface{}) (chan types.SubscriptionLog, event.Subscription, error) {
	// Don't crash on a lazy user
	if opts == nil {
		opts = new(WatchOpts)
	}

	// Append the event selector to the query parameters and construct the topic set
	query = append([][]interface{}{{c.abi.Events[name].ID}}, query...)

	topics, err := abi.MakeTopics(query...)
	if err != nil {
		return nil, nil, err
	}
	// Start the background filtering
	logs := make(chan types.SubscriptionLog, 128)

	config := types.LogFilter{
		Address: []types.Address{c.address},
		Topics:  converHashesListToCfx(topics),
	}
	if opts.Start != nil {
		config.FromEpoch = opts.Start
	}
	sub, err := c.filterer.SubscribeLogs(logs, config)
	if err != nil {
		return nil, nil, err
	}
	return logs, sub, nil
}

// indexedTopics returns the indexed arguments of the event and their topics in the log, and returns error if the log is
// not emitted by the event. Anonymous events are not supported because they can't be identified.
func (c *BoundContract) indexedTopics(event string, log types.Log) (abi.Arguments, []common.Hash, error) {
	definition, ok := c.abi.Events[event]
	if !ok {
		return nil, nil, errors.Errorf("event %v not found in abi", event)
	}

	topics := convertCfxHashesToCommon(log.Topics)
	if len(topics) == 0 {
		return nil, nil, ErrNoEventSignature
	}
	if topics[0] != definition.ID {
		return nil, nil, ErrEventSignatureMismatch
	}

	var indexed abi.Arguments
	for _, arg := range definition.Inputs {
		if arg.Indexed {
			if arg.Type.T == abi.TupleTy {
				// The topic is the hash of tuple, as same as the one of bytes. Parsing topics of tuples is not supported by the abi package.
				arg.Type = abi.Type{T: abi.BytesTy}
			}
			indexed = append(indexed, arg)
		}
	}
	return indexed, topics[1:], nil
}

// UnpackLog unpacks a retrieved log into the provided output structure. It returns ErrNoEventSignature or
// ErrEventSignatureMismatch if the log is not emitted by the event. The address of the log is not checked.
func (c *BoundContract) UnpackLog(out interface{}, event string, log types.Log) error {
	indexed, topics, err := c.indexedTopics(event, log)
	if err != nil {
		return err
	}
	if len(log.Data) > 0 {
		if err := c.abi.UnpackIntoInterface(out, event, log.Data); err != nil {
			return err
		}
	}
	return parseTopics(out, indexed, topics)
}

// parseTopics is same as abi.ParseTopics, but returns error instead of panic if the type of any field is unexpected, for
// example the field generated by old cfxabigen for an indexed array is not a hash.
func parseTopics(out interface{}, indexed abi.Arguments, topics []common.Hash) error {
	values := make(map[string]interface{})
	if err := abi.ParseTopicsIntoMap(values, indexed, topics); err != nil {
		return err
	}
	for _, arg := range indexed {
		field := reflect.ValueOf(out).Elem().FieldByName(abi.ToCamelCase(arg.Name))
		if !field.IsValid() {
			return errors.Errorf("field of indexed argument %v not found in %T", arg.Name, out)
		}
		value := reflect.ValueOf(values[arg.Name])
		if !value.Type().AssignableTo(field.Type()) {
			return errors.Errorf("can't set indexed argument %v of type %v to the field of type %v in %T, please re-generate the code if it's generated by cfxabigen", arg.Name, value.Type(), field.Type(), out)
		}
		field.Set(value)
	}
	return nil
}

// UnpackLogIntoMap unpacks a retrieved log into the provided map. It returns the same errors as UnpackLog.
func (c *BoundContract) UnpackLogIntoMap(out map[string]interface{}, event string, log types.Log) error {
	indexed, topics, err := c.indexedTopics(event, log)
	if err != nil {
		return err
	}
	if len(log.Data) > 0 {
		if err := c.abi.UnpackIntoMap(out, event, log.Data); err != nil {
			return err
		}
	}
	return abi.ParseTopicsIntoMap(out, indexed, topics)
}

func converHashesListToCfx(topicsList [][]common.Hash) [][]types.Hash {
	topicsListInCfxHash := [][]types.Hash{}
	for _, topics := range topicsList {
		var topicsInCfxHash []types.Hash
		for _, vv := range topics {
			topicsInCfxHash = append(topicsInCfxHash, types.Hash(vv.String()))
		}
		topicsListInCfxHash = append(topicsListInCfxHash, topicsInCfxHash)
	}
	return topicsListInCfxHash
}

func convertCfxHashesToCommon(hashs []types.Hash) []common.Hash {
	topicsInCommon := []common.Hash{}
	for a := 0; a < len(hashs); a++ {
		topicInCommon := common.HexToHash(hashs[a].String())
		topicsInCommon = append(topicsInCommon, topicInCommon)
	}
	return topicsInCommon
}
