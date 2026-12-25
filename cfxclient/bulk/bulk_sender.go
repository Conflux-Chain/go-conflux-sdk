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
type BulkSender struct {
	signableCaller     sdk.ClientOperator
	unsignedTxs        []*types.UnsignedTransaction
	bulkEstimateErrors *ErrBulkEstimate
	isPopulated        bool
	nonceSource        types.NonceType // the one used by last population
	// the nonces of the transactions not sent yet when they are populated, including the ones specified by user
	populatedNonces map[*types.UnsignedTransaction]populatedNonce
	// the generated nonces which are being generated again
	previousNonces map[*types.UnsignedTransaction]*hexutil.Big
}

// populatedNonce is used to check if the nonce or sender of transaction is changed by user after populated.
type populatedNonce struct {
	sender      string // the nonce key of sender
	pointer     *hexutil.Big
	value       *big.Int
	isGenerated bool
}

// NewBulkSender creates new bulk sender instance
func NewBulkSender(signableClient sdk.Client) *BulkSender {
	return &BulkSender{
		signableCaller: &signableClient,
	}
}

// AppendTransaction append unsigned transaction to queue
func (b *BulkSender) AppendTransaction(tx *types.UnsignedTransaction) *BulkSender {
	b.unsignedTxs = append(b.unsignedTxs, tx)
	return b
}

// PopulateTransactions fill missing fields and nonce for unsigned transactions in queue.
// nonceSouce means use pending nonce or nonce be the nonce of first tx not setted nonce.
// if set NONCE_TYPE_AUTO, it will use nonce when exist pending txs because of notEnoughCash/notEnoughCash/outDatedStatus/outOfEpochHeight/noncefuture
// and use pending nonce when no pending txs.
// The transactions failed to estimate are not changed, so that they can be sent by the client of another network or chain.
// When populating them again, the nonces generated for all transactions of the same sender are generated again to keep the
// order in queue, so call Clear before that if the populated ones are already sent without SignAndSend. It returns error if
// any of these nonces is less than the next one of sender.
func (b *BulkSender) PopulateTransactions(nonceSource types.NonceType) ([]*types.UnsignedTransaction, error) {
	defaultAccount, chainID, networkId, gasPrice, epochHeight, err := b.getChainInfos()
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if defaultAccount == nil {
		return nil, errors.Wrap(err, "failed to pupulate, no account found")
	}

	// complete the network before requesting nonces, the node may reject the address without network
	txs, err := b.completeTransactions(defaultAccount, networkId, uint32(*chainID))
	if err != nil {
		return nil, err
	}

	// populate the copies, so that no transaction is bound to the network of client if failed
	populated := &BulkSender{signableCaller: b.signableCaller, unsignedTxs: txs, previousNonces: b.resetGeneratedNonces(txs)}
	estimateErrs, err := populated.populateCompleted(nonceSource, gasPrice, epochHeight)
	if err != nil {
		return nil, err
	}
	populatedNonces := make(map[*types.UnsignedTransaction]populatedNonce)
	for i, utx := range b.unsignedTxs {
		// the nonces specified by user are recorded too, because the generated ones depend on them
		if _, ok := populatedNonces[utx]; !ok && txs[i].Nonce != nil {
			nonce := txs[i].Nonce
			isGenerated := nonce != utx.Nonce || b.isNonceGenerated(utx)
			populatedNonces[utx] = populatedNonce{nonceKey(txs[i].From), nonce, new(big.Int).Set(nonce.ToInt()), isGenerated}
		}
		if estimateErrs != nil && (*estimateErrs)[i] != nil {
			// the generated nonce is reset and may be used by others
			if txs[i].Nonce == nil {
				utx.Nonce = nil
			}
			continue
		}
		*utx = *txs[i]
	}
	b.populatedNonces = populatedNonces

	// return results, estimatErrs
	b.isPopulated, b.nonceSource = true, nonceSource
	if estimateErrs != nil {
		b.bulkEstimateErrors = estimateErrs
		return b.unsignedTxs, b.bulkEstimateErrors
	}
	return b.unsignedTxs, nil
}

// isNonceGenerated returns true if the nonce of transaction in queue is generated and not changed by user after that.
func (b *BulkSender) isNonceGenerated(utx *types.UnsignedTransaction) bool {
	populated, ok := b.populatedNonces[utx]
	return ok && populated.isGenerated && utx.Nonce != nil && populated.pointer == utx.Nonce && populated.value.Cmp(utx.Nonce.ToInt()) == 0
}

// sendersToGenerateNonces returns the senders who have transactions without nonce, or of which the generated nonce is also
// used by another transaction. If the nonce or sender of transaction is changed by user after it's populated, the original
// sender is returned too because the following transactions are blocked by the missing nonce.
// The txs are the transactions in queue or their copies.
func (b *BulkSender) sendersToGenerateNonces(txs []*types.UnsignedTransaction) map[string]bool {
	senders := make(map[string]bool)
	owners := make(map[string]*types.UnsignedTransaction)
	for i, utx := range b.unsignedTxs {
		user := nonceKey(txs[i].From)
		populated, ok := b.populatedNonces[utx]
		isSenderChanged := ok && populated.sender != user
		if isSenderChanged || (ok && utx.Nonce != nil && populated.value.Cmp(utx.Nonce.ToInt()) != 0) {
			senders[populated.sender] = true
		}
		if txs[i].Nonce == nil || (isSenderChanged && b.isNonceGenerated(utx)) {
			senders[user] = true
			continue
		}
		key := user + txs[i].Nonce.String()
		owner := owners[key]
		if owner != nil && owner != utx && (b.isNonceGenerated(owner) || b.isNonceGenerated(utx)) {
			senders[user] = true
		}
		if owner == nil || b.isNonceGenerated(utx) {
			owners[key] = utx
		}
	}
	return senders
}

// resetGeneratedNonces removes all generated nonces of the senders who need to generate nonces from the copies of
// transactions in queue, and returns the removed ones except the ones generated for another sender. If only some of them are
// generated again, the order of execution may be different from the queue.
func (b *BulkSender) resetGeneratedNonces(txs []*types.UnsignedTransaction) map[*types.UnsignedTransaction]*hexutil.Big {
	senders := b.sendersToGenerateNonces(txs)
	removed := make(map[*types.UnsignedTransaction]*hexutil.Big)
	for i, utx := range b.unsignedTxs {
		user := nonceKey(txs[i].From)
		if !senders[user] || !b.isNonceGenerated(utx) {
			continue
		}
		txs[i].Nonce = nil
		if b.populatedNonces[utx].sender == user {
			removed[txs[i]] = utx.Nonce
		}
	}
	return removed
}

// checkPreviousNonces returns error if any of the removed nonces is less than the next one of sender. It's used by a
// transaction out of queue, which may be the same one sent by user, so it's unsafe to either keep or change the nonce.
func (b *BulkSender) checkPreviousNonces(nextNonces map[string]*big.Int) error {
	for i, utx := range b.unsignedTxs {
		previous := b.previousNonces[utx]
		if previous != nil && utx.Nonce == nil && previous.ToInt().Cmp(nextNonces[nonceKey(utx.From)]) < 0 {
			return errors.Errorf("nonce %v generated for the %vth transaction is already used, set its nonce to nil to generate again if it's not sent, otherwise remove it from queue",
				previous.ToInt(), i)
		}
	}
	return nil
}

// populateCompleted fills the missing fields of transactions of which the addresses and chain ID are completed.
func (b *BulkSender) populateCompleted(nonceSource types.NonceType, gasPrice *hexutil.Big, epochHeight *hexutil.Uint64) (*ErrBulkEstimate, error) {
	// the dynamic fees are required for estimating
	if err := b.populateDynamicFees(); err != nil {
		return nil, err
	}

	estimateErrs, err := b.populateGasAndStorage()
	if err != nil {
		return nil, err
	}

	// set nonce
	userNextNonceCache, err := b.gatherInitNextNonces(nonceSource)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if err := b.checkPreviousNonces(userNextNonceCache); err != nil {
		return nil, err
	}
	userUsedNoncesMap := b.gatherUsedNonces()
	for i, utx := range b.unsignedTxs {
		if estimateErrs != nil && (*estimateErrs)[i] != nil {
			continue
		}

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
	return estimateErrs, nil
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
// returns error if any of them belongs to another network or chain, or has conflicted fees. The defaultAccount is used for the ones without from
// address. It doesn't change the transactions, and the one appended several times has a single copy.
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

func (b *BulkSender) populateGasAndStorage() (*ErrBulkEstimate, error) {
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
		return nil, errors.WithStack(err)
	}

	estimateErrors := ErrBulkEstimate{}
	for i, e := range errPtrs {
		// not estimate because of both StorageLimit and Gas have values
		if e == nil || *e == nil {
			continue
		}
		estimateErrors[i] = &ErrEstimate{*e}
	}

	for i, utx := range b.unsignedTxs {

		if _, ok := estimateErrors[i]; ok {
			continue
		}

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

	if len(estimateErrors) > 0 {
		return &estimateErrors, nil
	}
	return nil, nil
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
	b.unsignedTxs = b.unsignedTxs[:0]
	b.isPopulated = false
	b.populatedNonces = nil
}

// IsPopulated returns true if all transactions in queue are populated. It's false if there are transactions appended
// after populated or failed to estimate, unless all fields of them are set by user and their nonces are not generated for others.
func (b *BulkSender) IsPopulated() bool {
	if !b.isPopulated {
		return false
	}
	for _, utx := range b.unsignedTxs {
		if utx.From == nil || utx.ChainID == nil || utx.Nonce == nil || utx.Gas == nil || utx.StorageLimit == nil ||
			utx.EpochHeight == nil || utx.Value == nil {
			return false
		}
		if hasDynamicFees(utx) {
			if utx.Type == nil || utx.MaxFeePerGas == nil || utx.MaxPriorityFeePerGas == nil {
				return false
			}
		} else if utx.GasPrice == nil {
			return false
		}
	}
	return len(b.sendersToGenerateNonces(b.unsignedTxs)) == 0
}

// SignAndSend signs and sends all unsigned transactions in queue by rpc call "batch" on one request
// and returns the result of sending transactions.
// If there is any error on rpc "batch", it will be returned with err not nil.
// If there is no error on rpc "batch", it will return the txHashes or txErrors of sending transactions.
// The transactions not populated are populated first, and none of transactions is sent if failed to populate any of them.
func (b *BulkSender) SignAndSend() (txHashes []*types.Hash, txErrors []error, err error) {
	if !b.IsPopulated() {
		nonceSource := types.NONCE_TYPE_AUTO
		if b.isPopulated {
			nonceSource = b.nonceSource
		}
		_, err := b.PopulateTransactions(nonceSource)
		if err != nil {
			return nil, nil, err
		}
	}

	// the transactions may be changed or appended after populated, and the network of to address is lost after signing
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
		// sign the checked ones, so that the account manager of another network rejects the from address too
		var err error
		rawTxs[i], err = b.signableCaller.GetAccountManager().SignTransaction(*txs[i])
		if err != nil {
			return nil, nil, errors.Wrapf(err, "failed to encode the %vth transaction: %+v", i, utx)
		}
	}

	// the nonces must not be changed any more, otherwise the transactions may be executed twice
	b.populatedNonces = nil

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
