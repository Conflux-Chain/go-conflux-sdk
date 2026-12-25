package bind

import (
	"context"
	"encoding/binary"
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
func DeployContract(opts *TransactOpts, abi abi.ABI, bytecode []byte, backend ContractBackend, params ...interface{}) (*types.UnsignedTransaction, *types.Hash, *BoundContract, error) {
	// Otherwise try to deploy the contract
	c := NewBoundContract(types.Address{}, abi, backend, backend, backend)

	input, err := c.abi.Pack("", params...)
	if err != nil {
		return nil, nil, nil, err
	}
	tx, hash, err := c.transact(opts, nil, append(bytecode, input...))
	if err != nil {
		return nil, nil, nil, err
	}

	return tx, hash, c, nil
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
	return c.transact(opts, &c.address, input)
}

// RawTransact initiates a transaction with the given raw calldata as the input.
// It's usually used to initiate transactions for invoking **Fallback** function.
func (c *BoundContract) RawTransact(opts *TransactOpts, calldata []byte) (*types.UnsignedTransaction, *types.Hash, error) {
	// todo(rjl493456442) check the method is payable or not,
	// reject invalid transaction at the first place
	return c.transact(opts, &c.address, calldata)
}

// Transfer initiates a plain transaction to move funds to the contract, calling
// its default method if one is available.
func (c *BoundContract) Transfer(opts *TransactOpts) (*types.UnsignedTransaction, *types.Hash, error) {
	// todo(rjl493456442) check the payable fallback or receive is defined
	// or not, reject invalid transaction at the first place
	return c.transact(opts, &c.address, nil)
}

func (c *BoundContract) transact(opts *TransactOpts, contract *types.Address, input []byte) (*types.UnsignedTransaction, *types.Hash, error) {
	utxBase := opts
	if opts == nil {
		utxBase = &TransactOpts{}
	}
	utx := types.UnsignedTransaction{
		UnsignedTransactionBase: types.UnsignedTransactionBase(*utxBase),
		To:                      contract,
		Data:                    types.NewBytes(input),
	}

	c.transactor.ApplyUnsignedTransactionDefault(&utx)

	hash, err := c.transactor.SendTransaction(utx)
	if err != nil {
		return nil, nil, err
	}

	return &utx, &hash, err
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
// and returns error if failed to pack params.
func (c *BoundContract) GenUnsignedTransactionWithError(opts *TransactOpts, method string, params ...interface{}) (types.UnsignedTransaction, error) {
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

	// Start the background filtering
	logs := make(chan types.Log, 128)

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

// UnpackLog unpacks a retrieved log into the provided output structure.
func (c *BoundContract) UnpackLog(out interface{}, event string, log types.Log) error {
	if len(log.Data) > 0 {
		if err := c.abi.UnpackIntoInterface(out, event, log.Data); err != nil {
			return err
		}
	}
	var indexed abi.Arguments
	for _, arg := range c.abi.Events[event].Inputs {
		if arg.Indexed {
			indexed = append(indexed, arg)
		}
	}

	topicsInCommon := convertCfxHashesToCommon(log.Topics)
	return abi.ParseTopics(out, indexed, topicsInCommon[1:])
}

// UnpackLogIntoMap unpacks a retrieved log into the provided map.
func (c *BoundContract) UnpackLogIntoMap(out map[string]interface{}, event string, log types.Log) error {
	if len(log.Data) > 0 {
		if err := c.abi.UnpackIntoMap(out, event, log.Data); err != nil {
			return err
		}
	}
	var indexed abi.Arguments
	for _, arg := range c.abi.Events[event].Inputs {
		if arg.Indexed {
			indexed = append(indexed, arg)
		}
	}
	topicsInCommon := convertCfxHashesToCommon(log.Topics)
	return abi.ParseTopicsIntoMap(out, indexed, topicsInCommon[1:])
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
