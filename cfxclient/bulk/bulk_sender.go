package bulk

import (
	"math/big"

	sdk "github.com/Conflux-Chain/go-conflux-sdk"
	"github.com/Conflux-Chain/go-conflux-sdk/constants"
	"github.com/Conflux-Chain/go-conflux-sdk/internal/addressutil"
	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/pkg/errors"
)

// BulkSender used for bulk send unsigned tranactions in one request to improve efficiency,
// it will auto populate missing fields and nonce of unsigned transactions in queue before send.
//
// The queue is frozen once it's populated, call Clear to start a new one.
type BulkSender struct {
	signableCaller sdk.ClientOperator
	unsignedTxs    []*types.UnsignedTransaction
	isPopulated    bool
	populatedTxs   []populatedTx   // the frozen queue
	nonceSource    types.NonceType // the one used by last population, NONCE_TYPE_AUTO by default
}

// populatedTx records the fields which can't be changed after populated, because the nonces of other transactions depend
// on them.
type populatedTx struct {
	tx     *types.UnsignedTransaction
	sender string // the nonce key of sender
	nonce  *big.Int
}

// NewBulkSender creates new bulk sender instance
func NewBulkSender(signableClient sdk.Client) *BulkSender {
	return &BulkSender{
		signableCaller: &signableClient,
	}
}

// AppendTransaction append unsigned transaction to queue. It must be called before the queue is populated, otherwise
// SignAndSend returns error.
func (b *BulkSender) AppendTransaction(tx *types.UnsignedTransaction) *BulkSender {
	b.unsignedTxs = append(b.unsignedTxs, tx)
	return b
}

// PopulateTransactions fill missing fields and nonce for unsigned transactions in queue.
// nonceSouce means use pending nonce or nonce be the nonce of first tx not setted nonce.
// if set NONCE_TYPE_AUTO, it will use nonce when exist pending txs because of notEnoughCash/notEnoughCash/outDatedStatus/outOfEpochHeight/noncefuture
// and use pending nonce when no pending txs.
//
// None of transactions is changed if it returns error, so that they can be corrected and populated again, or sent by the
// client of another network or chain. The error is *ErrBulkEstimate if failed to estimate any of them.
//
// After it succeeds, no transaction can be appended, and the sender and nonce of transactions can't be changed, but other
// fields can, such as gas. Call SignAndSend to send them, or Clear to start a new queue.
func (b *BulkSender) PopulateTransactions(nonceSource types.NonceType) ([]*types.UnsignedTransaction, error) {
	if b.isPopulated {
		return nil, errors.New("the transactions are already populated, call SignAndSend to send them or Clear to start a new queue")
	}
	b.nonceSource = nonceSource

	defaultAccount, chainID, networkId, gasPrice, epochHeight, err := b.getChainInfos()
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if defaultAccount == nil {
		return nil, errors.New("failed to populate, no account found")
	}

	// complete the network before requesting nonces, the node may reject the address without network
	txs, err := b.completeTransactions(defaultAccount, networkId, uint32(*chainID))
	if err != nil {
		return nil, err
	}

	// populate the copies, so that no transaction is changed if failed
	populated := &BulkSender{signableCaller: b.signableCaller, unsignedTxs: txs}
	if err := populated.populateCompleted(nonceSource, gasPrice, epochHeight); err != nil {
		return nil, err
	}

	b.populatedTxs = make([]populatedTx, len(txs))
	for i, utx := range b.unsignedTxs {
		*utx = *txs[i]
		b.populatedTxs[i] = populatedTx{utx, nonceKey(utx.From), new(big.Int).Set(utx.Nonce.ToInt())}
	}
	b.isPopulated = true
	return b.unsignedTxs, nil
}

// checkFrozen returns error if the queue, or the sender or nonce of any transaction is changed after populated.
func (b *BulkSender) checkFrozen() error {
	const suggestion = "call Clear and append the transactions again to change them"
	if len(b.unsignedTxs) != len(b.populatedTxs) {
		return errors.Errorf("%v transactions are appended after populated, %v", len(b.unsignedTxs)-len(b.populatedTxs), suggestion)
	}
	for i, populated := range b.populatedTxs {
		utx := b.unsignedTxs[i]
		if utx != populated.tx {
			return errors.Errorf("the %vth transaction is replaced after populated, %v", i, suggestion)
		}
		if utx.From == nil || nonceKey(utx.From) != populated.sender {
			return errors.Errorf("the sender of the %vth transaction is changed after populated, %v", i, suggestion)
		}
		if utx.Nonce == nil || utx.Nonce.ToInt().Cmp(populated.nonce) != 0 {
			return errors.Errorf("the nonce of the %vth transaction is changed after populated, %v", i, suggestion)
		}
	}
	return nil
}

// checkFields returns error if any field is removed after populated, it's regarded as 0 when signing. The sender, nonce and
// chain ID are not checked.
func checkFields(tx *types.UnsignedTransaction) error {
	isDynamic := hasDynamicFees(tx)
	for _, field := range []struct {
		name      string
		isMissing bool
	}{
		{"gas", tx.Gas == nil},
		{"storageLimit", tx.StorageLimit == nil},
		{"epochHeight", tx.EpochHeight == nil},
		{"value", tx.Value == nil},
		{"gasPrice", !isDynamic && tx.GasPrice == nil},
		{"type", isDynamic && tx.Type == nil},
		{"maxFeePerGas", isDynamic && tx.MaxFeePerGas == nil},
		{"maxPriorityFeePerGas", isDynamic && tx.MaxPriorityFeePerGas == nil},
	} {
		if field.isMissing {
			return errors.Errorf("missing %v", field.name)
		}
	}
	return nil
}

// populateCompleted fills the missing fields of transactions of which the addresses and chain ID are completed.
func (b *BulkSender) populateCompleted(nonceSource types.NonceType, gasPrice *hexutil.Big, epochHeight *hexutil.Uint64) error {
	// the dynamic fees are required for estimating
	if err := b.populateDynamicFees(); err != nil {
		return err
	}

	if err := b.populateGasAndStorage(); err != nil {
		return err
	}

	// set nonce
	userNextNonceCache, err := b.gatherInitNextNonces(nonceSource)
	if err != nil {
		return errors.WithStack(err)
	}
	userUsedNoncesMap := b.gatherUsedNonces()
	for _, utx := range b.unsignedTxs {
		// don't share the values between transactions, they may be changed by user
		if utx.GasPrice == nil && !hasDynamicFees(utx) {
			utx.GasPrice = copyBig(gasPrice.ToInt())
		}

		if utx.EpochHeight == nil {
			utx.EpochHeight = types.NewUint64(uint64(*epochHeight))
		}

		if utx.Value == nil {
			utx.Value = types.NewBigInt(0)
		}

		if utx.Nonce == nil {
			from := nonceKey(utx.From)
			// avoid to reuse user used nonce, increase it if transactions used the nonce in cache
			for b.checkIsNonceUsed(userUsedNoncesMap, utx.From, (*hexutil.Big)(userNextNonceCache[from])) {
				userNextNonceCache[from] = big.NewInt(0).Add(userNextNonceCache[from], big.NewInt(1))
			}
			utx.Nonce = (*hexutil.Big)(userNextNonceCache[from])
			userNextNonceCache[from] = big.NewInt(0).Add(userNextNonceCache[from], big.NewInt(1))
		}
	}
	return nil
}

// hasDynamicFees returns true if the fees of transaction are maxFeePerGas and maxPriorityFeePerGas instead of gasPrice.
func hasDynamicFees(tx *types.UnsignedTransaction) bool {
	if tx.Type == nil {
		return tx.GasPrice == nil && (tx.MaxFeePerGas != nil || tx.MaxPriorityFeePerGas != nil)
	}
	return *tx.Type == types.TRANSACTION_TYPE_1559
}

// checkFees returns error if the fees conflict with each other or the type of transaction, the conflicted ones are lost
// after signing. The missing fees are not checked.
func checkFees(tx *types.UnsignedTransaction) error {
	if tx.MaxFeePerGas == nil && tx.MaxPriorityFeePerGas == nil {
		return nil
	}
	if tx.GasPrice != nil {
		return errors.New("both gasPrice and (maxFeePerGas or maxPriorityFeePerGas) specified")
	}
	if tx.Type != nil && *tx.Type != types.TRANSACTION_TYPE_1559 {
		return errors.Errorf("maxFeePerGas or maxPriorityFeePerGas specified for transaction of type %v", *tx.Type)
	}
	if tx.MaxFeePerGas != nil && tx.MaxPriorityFeePerGas != nil && tx.MaxFeePerGas.ToInt().Cmp(tx.MaxPriorityFeePerGas.ToInt()) < 0 {
		return errors.Errorf("maxFeePerGas (%v) < maxPriorityFeePerGas (%v)", tx.MaxFeePerGas, tx.MaxPriorityFeePerGas)
	}
	return nil
}

func copyBig(value *big.Int) *hexutil.Big {
	return types.NewBigIntByRaw(new(big.Int).Set(value))
}

// populateDynamicFees fills the missing fees of transactions of type 1559, as same as Client.SendTransaction.
func (b *BulkSender) populateDynamicFees() error {
	var baseFee, priorityFee *big.Int
	for i, utx := range b.unsignedTxs {
		if !hasDynamicFees(utx) {
			continue
		}

		// the transaction is signed as legacy one if type is nil
		utx.Type = types.TRANSACTION_TYPE_1559.Ptr()
		if utx.GasPrice != nil {
			fee := utx.GasPrice.ToInt()
			utx.MaxFeePerGas, utx.MaxPriorityFeePerGas, utx.GasPrice = copyBig(fee), copyBig(fee), nil
			continue
		}

		var err error
		if utx.MaxPriorityFeePerGas == nil {
			if priorityFee == nil {
				if priorityFee, err = b.getPriorityFee(); err != nil {
					return err
				}
			}
			utx.MaxPriorityFeePerGas = copyBig(priorityFee)
		}
		if utx.MaxFeePerGas == nil {
			if baseFee == nil {
				if baseFee, err = b.getBaseFee(); err != nil {
					return err
				}
			}
			maxFee := new(big.Int).Mul(baseFee, big.NewInt(2))
			utx.MaxFeePerGas = types.NewBigIntByRaw(maxFee.Add(maxFee, utx.MaxPriorityFeePerGas.ToInt()))
		}
		if err := checkFees(utx); err != nil {
			return errors.Wrapf(err, "invalid fees of the %vth transaction", i)
		}
	}
	return nil
}

func (b *BulkSender) getBaseFee() (*big.Int, error) {
	block, err := b.signableCaller.GetBlockSummaryByEpoch(types.EpochLatestState)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get base fee")
	}
	if block == nil || block.BaseFeePerGas == nil {
		return nil, errors.New("failed to populate maxFeePerGas, 1559 is not supported by the chain")
	}
	return block.BaseFeePerGas.ToInt(), nil
}

func (b *BulkSender) getPriorityFee() (*big.Int, error) {
	fee, err := b.signableCaller.GetMaxPriorityFeePerGas()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get max priority fee")
	}
	if fee == nil {
		return nil, errors.New("failed to get max priority fee, the response is null")
	}
	return fee.ToInt(), nil
}

// completeTransactions returns the copies of transactions in queue of which the addresses and chain ID are completed, and
// returns error if any of them belongs to another network or chain, or has conflicted fees. The defaultAccount is used for
// the ones without from address. It doesn't change the transactions, and the one appended several times has a single copy.
func (b *BulkSender) completeTransactions(defaultAccount *types.Address, networkID, chainID uint32) ([]*types.UnsignedTransaction, error) {
	txs := make([]*types.UnsignedTransaction, len(b.unsignedTxs))
	copies := make(map[*types.UnsignedTransaction]*types.UnsignedTransaction)
	for i, utx := range b.unsignedTxs {
		if copies[utx] != nil {
			txs[i] = copies[utx]
			continue
		}
		tx := *utx
		if tx.From == nil {
			tx.From = defaultAccount
		}
		tx, err := addressutil.CompleteTransaction(tx, networkID, chainID)
		if err != nil {
			return nil, errors.Wrapf(err, "invalid network or chain of the %vth transaction", i)
		}
		if err := checkFees(&tx); err != nil {
			return nil, errors.Wrapf(err, "invalid fees of the %vth transaction", i)
		}
		txs[i], copies[utx] = &tx, &tx
	}
	return txs, nil
}

// populateGasAndStorage returns *ErrBulkEstimate if failed to estimate any of transactions.
func (b *BulkSender) populateGasAndStorage() error {
	estimatPtrs, errPtrs := make([]*types.Estimate, len(b.unsignedTxs)), make([]*error, len(b.unsignedTxs))
	bulkCaller := NewBulkCaller(b.signableCaller)
	for i, utx := range b.unsignedTxs {
		if utx.StorageLimit != nil && utx.Gas != nil {
			continue
		}
		callReq := new(types.CallRequest)
		callReq.FillByUnsignedTx(utx)

		estimatPtrs[i], errPtrs[i] = bulkCaller.EstimateGasAndCollateral(*callReq)
	}

	err := bulkCaller.Execute()
	if err != nil {
		return errors.WithStack(err)
	}

	estimateErrors := ErrBulkEstimate{}
	for i, e := range errPtrs {
		// not estimate because of both StorageLimit and Gas have values
		if e == nil || *e == nil {
			continue
		}
		estimateErrors[i] = &ErrEstimate{*e}
	}
	if len(estimateErrors) > 0 {
		return &estimateErrors
	}

	for i, utx := range b.unsignedTxs {
		if utx.StorageLimit != nil && utx.Gas != nil {
			continue
		}

		if utx.Gas == nil {
			utx.Gas = estimatPtrs[i].GasLimit
		}

		if utx.StorageLimit == nil {
			utx.StorageLimit = types.NewUint64(estimatPtrs[i].StorageCollateralized.ToInt().Uint64())
		}
	}

	return nil
}

// nonceKey returns the key to identify the account in nonce relating maps. It's the hex address
// because an account may have several base32 formats.
func nonceKey(account *cfxaddress.Address) string {
	return account.GetHexAddress()
}

func (b *BulkSender) gatherUsedNonces() map[string]map[string]bool {
	result := make(map[string]map[string]bool)
	for _, utx := range b.unsignedTxs {
		if utx.Nonce != nil && utx.From != nil {
			from, nonce := nonceKey(utx.From), utx.Nonce.String()
			if result[from] == nil {
				result[from] = make(map[string]bool)
			}
			result[from][nonce] = true
		}
	}
	return result
}

func (b *BulkSender) gatherInitNextNonces(nonceSource types.NonceType) (map[string]*big.Int, error) {
	result := make(map[string]*big.Int)

	bulkCaller := NewBulkCaller(b.signableCaller)
	isUserCached := make(map[string]bool)
	poolNextNonces, poolNextNonceErrs := make(map[string]*hexutil.Big), make(map[string]*error)
	nextNonces, nextNonceErrs := make(map[string]*hexutil.Big), make(map[string]*error)

	for _, utx := range b.unsignedTxs {
		user := nonceKey(utx.From)
		if isUserCached[user] {
			continue
		}
		isUserCached[user] = true
		poolNextNonces[user], poolNextNonceErrs[user] = bulkCaller.Txpool().NextNonce(*utx.From)
		nextNonces[user], nextNonceErrs[user] = bulkCaller.GetNextNonce(*utx.From)
	}

	err := bulkCaller.Execute()
	if err != nil {
		return nil, errors.WithStack(err)
	}

	switch nonceSource {
	case types.NONCE_TYPE_PENDING_NONCE:
		for _, utx := range b.unsignedTxs {
			user := nonceKey(utx.From)
			if utx.Nonce != nil || result[user] != nil {
				continue
			}
			if *poolNextNonceErrs[user] != nil {
				return nil, errors.WithStack(*poolNextNonceErrs[user])
			}
			result[user] = poolNextNonces[user].ToInt()
		}
	case types.NONCE_TYPE_NONCE:
		for _, utx := range b.unsignedTxs {
			user := nonceKey(utx.From)
			if utx.Nonce != nil || result[user] != nil {
				continue
			}
			if *nextNonceErrs[user] != nil {
				return nil, errors.WithStack(*nextNonceErrs[user])
			}
			result[user] = nextNonces[user].ToInt()
		}
	case types.NONCE_TYPE_AUTO:
		pendingStatus, err := b.getSenderPendingStatus()
		if err != nil {
			return nil, errors.WithStack(err)
		}
		for _, utx := range b.unsignedTxs {
			user := nonceKey(utx.From)
			if utx.Nonce != nil || result[user] != nil {
				continue
			}
			if pendingStatus[user] {
				if *nextNonceErrs[user] != nil {
					return nil, errors.WithStack(*nextNonceErrs[user])
				}
				result[user] = nextNonces[user].ToInt()
			} else {
				if *poolNextNonceErrs[user] != nil {
					return nil, errors.WithStack(*poolNextNonceErrs[user])
				}
				result[user] = poolNextNonces[user].ToInt()
			}
		}
	}
	return result, nil
}

func (b *BulkSender) getSenderPendingStatus() (map[string]bool, error) {
	type pendingTxRes struct {
		from cfxaddress.Address
		res  *types.AccountPendingTransactions
		err  *error
	}

	senderPendingTxRes := make(map[string]*pendingTxRes)
	for _, v := range b.unsignedTxs {
		// the status is only used to generate nonces
		if v.Nonce == nil {
			senderPendingTxRes[nonceKey(v.From)] = &pendingTxRes{from: *v.From}
		}
	}
	if len(senderPendingTxRes) == 0 {
		return nil, nil
	}

	bulkCaller := NewBulkCaller(b.signableCaller)
	for _, pendingTxRes := range senderPendingTxRes {
		res, err := bulkCaller.GetAccountPendingTransactions(pendingTxRes.from, nil, nil)
		pendingTxRes.res = res
		pendingTxRes.err = err
	}

	// err means timeout
	if err := bulkCaller.Execute(); err != nil {
		return nil, err
	}

	result := make(map[string]bool)
	for user, v := range senderPendingTxRes {
		if *v.err != nil {
			return nil, errors.Wrapf(*v.err, "failed to get pending transactions of %v", v.from)
		}
		if v.res.PendingCount > 0 && v.res.FirstTxStatus != nil {
			isPending, _ := v.res.FirstTxStatus.IsPending()
			result[user] = isPending
		}
	}
	return result, nil
}

func (b *BulkSender) checkIsNonceUsed(usedCaches map[string]map[string]bool, user *cfxaddress.Address, nonce *hexutil.Big) bool {
	hasCache, ok := usedCaches[nonceKey(user)]
	if ok {
		return hasCache[nonce.String()]
	}
	return false
}

func (b *BulkSender) getChainInfos() (
	defaultAccount *cfxaddress.Address,
	chainID *hexutil.Uint,
	networkId uint32,
	gasPrice *hexutil.Big,
	epochHeight *hexutil.Uint64,
	err error,
) {
	_client := b.signableCaller

	_defaultAccount, err := _client.GetAccountManager().GetDefault()
	if err != nil {
		return nil, nil, 0, nil, nil, errors.Wrap(err, "failed to get default account")
	}

	// use the network and chain of client, which may be specified by user, as same as Client.SendTransaction
	networkId, err = _client.GetNetworkID()
	if err != nil {
		return nil, nil, 0, nil, nil, errors.Wrap(err, "failed to get network ID")
	}
	_chainID, err := _client.GetChainID()
	if err != nil {
		return nil, nil, 0, nil, nil, errors.Wrap(err, "failed to get chain ID")
	}

	bulkCaller := NewBulkCaller(_client)
	_gasPrice, gasPriceErr := bulkCaller.GetGasPrice()
	_epoch, epochErr := bulkCaller.GetEpochNumber(types.EpochLatestState)

	err = bulkCaller.Execute()
	if *gasPriceErr != nil {
		return nil, nil, 0, nil, nil, errors.Wrap(*gasPriceErr, "failed to bulk fetch chain infos")
	}
	if *epochErr != nil {
		return nil, nil, 0, nil, nil, errors.Wrap(*epochErr, "failed to bulk fetch chain infos")
	}
	if err != nil {
		return nil, nil, 0, nil, nil, errors.Wrap(err, "failed to bulk fetch chain infos")
	}

	_epochHeight := types.NewUint64(_epoch.ToInt().Uint64())

	// conflux responsed gasprice offen be 0, but the min gasprice is 1 when sending transaction, so do this
	if _gasPrice.ToInt().Cmp(big.NewInt(constants.MinGasprice)) < 1 {
		_gasPrice = types.NewBigInt(constants.MinGasprice)
	}

	chainIDInUint := hexutil.Uint(_chainID)
	return _defaultAccount, &chainIDInUint, networkId, _gasPrice, _epochHeight, nil
}

// Clear clear batch elems and errors in queue for new bulk call action
func (b *BulkSender) Clear() {
	// don't reuse the array, it's returned by PopulateTransactions and may be used to append the transactions again
	b.unsignedTxs, b.populatedTxs = nil, nil
	b.isPopulated, b.nonceSource = false, types.NONCE_TYPE_AUTO
}

// IsPopulated returns true if the queue is populated, and it's frozen until Clear is called.
func (b *BulkSender) IsPopulated() bool {
	return b.isPopulated
}

// SignAndSend signs and sends all unsigned transactions in queue by rpc call "batch" on one request
// and returns the result of sending transactions.
// If there is any error on rpc "batch", it will be returned with err not nil.
// If there is no error on rpc "batch", it will return the txHashes or txErrors of sending transactions.
// The transactions are populated first if they are not. None of them is sent if failed to populate or sign any of them, or if
// the queue, or the sender or nonce of any transaction is changed after populated.
func (b *BulkSender) SignAndSend() (txHashes []*types.Hash, txErrors []error, err error) {
	if !b.IsPopulated() {
		if _, err := b.PopulateTransactions(b.nonceSource); err != nil {
			return nil, nil, err
		}
	}
	if err := b.checkFrozen(); err != nil {
		return nil, nil, err
	}

	// other fields may be changed after populated, and the network of to address is lost after signing
	networkID, err := b.signableCaller.GetNetworkID()
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to get network ID")
	}
	chainID, err := b.signableCaller.GetChainID()
	if err != nil {
		return nil, nil, errors.Wrap(err, "failed to get chain ID")
	}
	txs, err := b.completeTransactions(nil, networkID, chainID)
	if err != nil {
		return nil, nil, err
	}

	rawTxs := make([][]byte, len(b.unsignedTxs))

	for i, utx := range b.unsignedTxs {
		if err := checkFields(txs[i]); err != nil {
			return nil, nil, errors.Wrapf(err, "invalid fields of the %vth transaction", i)
		}
		// sign the checked ones, so that the account manager of another network rejects the from address too
		var err error
		rawTxs[i], err = b.signableCaller.GetAccountManager().SignTransaction(*txs[i])
		if err != nil {
			return nil, nil, errors.Wrapf(err, "failed to encode the %vth transaction: %+v", i, utx)
		}
	}

	// send
	bulkCaller := NewBulkCaller(b.signableCaller)
	hashes := make([]*types.Hash, len(rawTxs))
	txErrs := make([]*error, len(rawTxs))
	for i, rawTx := range rawTxs {
		hashes[i], txErrs[i] = bulkCaller.Cfx().SendRawTransaction(rawTx)
	}

	err = bulkCaller.Execute()
	if err != nil {
		return nil, nil, errors.Wrapf(err, "failed to batch send transactions")
	}

	errorVals := make([]error, len(txErrs))
	for i, err := range txErrs {
		errorVals[i] = *err
	}

	return hashes, errorVals, err
}
