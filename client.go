// Copyright 2019 Conflux Foundation. All rights reserved.
// Conflux is free software and distributed under GNU General Public License.
// See http://www.gnu.org/licenses/

package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync/atomic"

	"math/big"
	"time"

	"github.com/Conflux-Chain/go-conflux-sdk/constants"
	"github.com/Conflux-Chain/go-conflux-sdk/internal/addressutil"
	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"
	sdkerrors "github.com/Conflux-Chain/go-conflux-sdk/types/errors"
	postypes "github.com/Conflux-Chain/go-conflux-sdk/types/pos"
	"github.com/mcuadros/go-defaults"
	rpc "github.com/openweb3/go-rpc-provider"
	"github.com/openweb3/go-rpc-provider/interfaces"
	providers "github.com/openweb3/go-rpc-provider/provider_wrapper"

	"github.com/Conflux-Chain/go-conflux-sdk/utils"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/pkg/errors"
)

const errMsgApplyTxValues = "failed to apply default transaction values"

// Client represents a client to interact with Conflux blockchain.
type Client struct {
	*providers.MiddlewarableProvider
	AccountManager AccountManagerOperator
	nodeURL        string

	// networkID and chainID are the ones specified by user, and the ones of node are in nodeIDs
	networkID *uint32
	chainID   *uint32
	nodeIDs   *atomic.Pointer[nodeIDs]
	option    ClientOption
	context   context.Context

	RpcTraceClient
	rpcPosClient    RpcPosClient
	rpcTxpoolClient RpcTxpoolClient
	rpcDebugClient  RpcDebugClient
	rpcFilterClient RpcFilterClient
}

// nodeIDs are the network ID and chain ID responded by node. They are cached together and never changed after that,
// and the cache is shared by the shallow copies of client.
type nodeIDs struct {
	networkID, chainID uint32
}

// ClientOption for set keystore path and flags for retry and timeout
//
// The simplest way to set logger is to use the types.DefaultCallRpcLog and types.DefaultBatchCallRPCLog
type ClientOption struct {
	KeystorePath string
	// retry
	RetryCount    int
	RetryInterval time.Duration `default:"1s"`
	// timeout of request
	RequestTimeout time.Duration `default:"30s"`
	// Maximum number of connections may be established. The default value is 512. It's only useful for http(s) prococal
	MaxConnectionPerHost int

	Logger io.Writer

	CircuitBreakerOption *providers.DefaultCircuitBreakerOption
}

// NewClient creates an instance of Client with specified conflux node url, it will creat account manager if option.KeystorePath not empty.
//
//	client, err := sdk.NewClient("https://test.confluxrpc.com", sdk.ClientOption{
//	    KeystorePath: "your keystore folder path",
//		RetryCount	: 3,
//	})
//	// query rpc
//	epoch, err := client.GetEpochNumber()
//	if err != nil {
//		panic(err)
//	}
//	// send transaction
//	chainID, err := client.GetNetworkID()
//	if err!=nil {
//	    panic(err)
//	}
//	from, err :=client.AccountManger().GetDefault()
//	if err!=nil {
//	    panic(err)
//	}
//	utx, err := client.CreateUnsignedTransaction(*from, cfxaddress.MustNewFromHex("0x1cad0b19bb29d4674531d6f115237e16afce377d", chainID), types.NewBigInt(1), nil)
//	if err!=nil {
//	    panic(err)
//	}
//	txhash, err := client.SendTransaction(utx)
func NewClient(nodeURL string, option ...ClientOption) (*Client, error) {
	realOption := ClientOption{}
	if len(option) > 0 {
		realOption = option[0]
	}

	client, err := newClientWithOption(nodeURL, realOption)
	if err != nil {
		return nil, errors.Wrap(err, "failed to new client with retry")
	}

	return client, nil
}

// MustNewClient same to NewClient but panic if failed
func MustNewClient(nodeURL string, option ...ClientOption) *Client {
	client, err := NewClient(nodeURL, option...)
	if err != nil {
		panic(err)
	}
	return client
}

// @deperacated use NewClientWithProvider instead
// NewClientWithRPCRequester creates client with specified rpcRequester
func NewClientWithRPCRequester(provider RpcRequester) (*Client, error) {
	return NewClientWithProvider(provider)
}

// NewClientWithProvider creates an instance of Client with specified provider, and will wrap it to create a MiddlewarableProvider for be able to hooking CallContext/BatchCallContext/Subscribe
func NewClientWithProvider(provider interfaces.Provider) (*Client, error) {
	client := &Client{
		MiddlewarableProvider: providers.NewMiddlewarableProvider(provider),
		nodeIDs:               new(atomic.Pointer[nodeIDs]),
	}
	client.rpcPosClient = NewRpcPosClient(client)
	client.rpcTxpoolClient = NewRpcTxpoolClient(client)
	client.rpcDebugClient = NewRpcDebugClient(client)
	client.rpcFilterClient = NewRpcFilterClient(client)
	client.RpcTraceClient = NewRpcTraceClient(client)
	return client, nil
}

// NewClientWithRetry creates a retryable new instance of Client with specified conflux node url and retry options.
//
// the clientOption.RetryInterval will be set to 1 second if pass 0
func newClientWithOption(nodeURL string, clientOption ClientOption) (*Client, error) {

	var client Client
	defaults.SetDefaults(&clientOption)

	client.nodeURL = nodeURL
	client.nodeIDs = new(atomic.Pointer[nodeIDs])
	client.option = clientOption

	client.rpcPosClient = RpcPosClient{&client}
	client.rpcTxpoolClient = RpcTxpoolClient{&client}
	client.rpcDebugClient = RpcDebugClient{&client}
	client.rpcFilterClient = RpcFilterClient{&client}
	client.RpcTraceClient = RpcTraceClient{&client}

	p, err := providers.NewProviderWithOption(nodeURL, *clientOption.genProviderOption())
	if err != nil {
		return nil, errors.Wrap(err, "failed to new provider")
	}

	client.MiddlewarableProvider = p

	networkID, err := client.GetNetworkID()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get networkID")
	}

	if client.option.KeystorePath != "" {
		am := NewAccountManager(client.option.KeystorePath, networkID)
		client.SetAccountManager(am)
	}

	_, err = client.GetChainID()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get chainID")
	}

	return &client, nil
}

// WithContext creates a new Client with specified context
func (client *Client) WithContext(ctx context.Context) *Client {
	_client := *client
	_client.context = ctx
	// Bind namespace clients to the copy so RPC calls use its context.
	_client.rpcPosClient = NewRpcPosClient(&_client)
	_client.rpcTxpoolClient = NewRpcTxpoolClient(&_client)
	_client.rpcDebugClient = NewRpcDebugClient(&_client)
	_client.rpcFilterClient = NewRpcFilterClient(&_client)
	_client.RpcTraceClient = NewRpcTraceClient(&_client)
	return &_client
}

func (client *Client) getContext() context.Context {
	if client.context == nil {
		return context.Background()
	}
	return client.context
}

// Provider returns the middlewarable provider
func (client *Client) Provider() *providers.MiddlewarableProvider {
	return client.MiddlewarableProvider
}

// Pos returns RpcPosClient for invoke rpc with pos namespace
func (client *Client) Pos() RpcPos {
	return &client.rpcPosClient
}

// TxPool returns RpcTxPoolClient for invoke rpc with txpool namespace
func (client *Client) TxPool() RpcTxpool {
	return &client.rpcTxpoolClient
}

// Debug returns RpcDebugClient for invoke rpc with debug namespace
func (client *Client) Debug() RpcDebug {
	return &client.rpcDebugClient
}

func (client *Client) Filter() RpcFilter {
	return &client.rpcFilterClient
}

func (client *Client) Trace() RpcTrace {
	return &client.RpcTraceClient
}

// GetNodeURL returns node url
func (client *Client) GetNodeURL() string {
	return client.nodeURL
}

// GetAccountManager returns account manager of client
func (client *Client) GetAccountManager() AccountManagerOperator {
	return client.AccountManager
}

func (client *Client) SetNetworkId(networkId uint32) {
	client.networkID = &networkId
}

func (client *Client) SetChainId(chainId uint32) {
	client.chainID = &chainId
}

// NewAddress create conflux address by base32 string or hex40 string with the networkID of current client, and returns error
// if base32OrHex is base32 and belongs to another network.
func (client *Client) NewAddress(base32OrHex string) (types.Address, error) {
	networkID, err := client.GetNetworkID()
	if err != nil {
		return types.Address{}, err
	}
	return cfxaddress.New(base32OrHex, networkID)
}

// MustNewAddress create conflux address by base32 string or hex40 string, and panics if error occurred, see NewAddress for details.
func (client *Client) MustNewAddress(base32OrHex string) types.Address {
	address, err := client.NewAddress(base32OrHex)
	if err != nil {
		panic(err)
	}
	return address
}

// CallRPC performs a JSON-RPC call with the given arguments and unmarshals into
// result if no error occurred.
//
// The result must be a pointer so that package json can unmarshal into it. You
// can also pass nil, in which case the result is ignored.
//
// You could use UseCallRpcMiddleware to add middleware for hooking CallRPC
func (client *Client) CallRPC(result interface{}, method string, args ...interface{}) error {
	return client.MiddlewarableProvider.CallContext(client.getContext(), result, method, args...)
}

// BatchCallRPC sends all given requests as a single batch and waits for the server
// to return a response for all of them.
//
// In contrast to Call, BatchCall only returns I/O errors. Any error specific to
// a request is reported through the Error field of the corresponding BatchElem.
//
// Note that batch calls may not be executed atomically on the server side.
//
// You could use UseBatchCallRpcMiddleware to add middleware for hooking BatchCallRPC
func (client *Client) BatchCallRPC(b []rpc.BatchElem) error {
	err := client.MiddlewarableProvider.BatchCallContext(client.getContext(), b)
	if err != nil {
		return err
	}

	for i := range b {
		if rpcErr, err2 := utils.ToRpcError(b[i].Error); err2 == nil {
			b[i].Error = rpcErr
		}
	}
	return nil

}

// func (client *Client) coreBatchCallContext(ctx context.Context, b []rpc.BatchElem) error {
// 	err := client.rpcRequester.BatchCallContext(ctx, b)
// 	if err != nil {
// 		return err
// 	}

// 	for i := range b {
// 		if rpcErr, err2 := utils.ToRpcError(b[i].Error); err2 == nil {
// 			b[i].Error = rpcErr
// 		}
// 	}
// 	return nil
// }

// SetAccountManager sets account manager for sign transaction
func (client *Client) SetAccountManager(accountManager AccountManagerOperator) {
	client.AccountManager = accountManager
}

// GetGasPrice returns the recent mean gas price.
func (client *Client) GetGasPrice() (gasPrice *hexutil.Big, err error) {
	err = client.wrappedCallRPC(&gasPrice, "cfx_gasPrice")
	return
}

// GetNextNonce returns the next transaction nonce of address
func (client *Client) GetNextNonce(address types.Address, epoch ...*types.EpochOrBlockHash) (nonce *hexutil.Big, err error) {
	realEpoch := get1stEpochOrBlockhashIfy(epoch)
	err = client.wrappedCallRPC(&nonce, "cfx_getNextNonce", address, realEpoch)
	return
}

// GetStatus returns status of connecting conflux node
func (client *Client) GetStatus() (status types.Status, err error) {
	err = client.wrappedCallRPC(&status, "cfx_getStatus")
	return
}

// GetNetworkID returns networkID of connecting conflux node
func (client *Client) GetNetworkID() (uint32, error) {
	if client.networkID != nil {
		return *client.networkID, nil
	}

	ids, err := client.getNodeIDs()
	if err != nil {
		return 0, err
	}
	return ids.networkID, nil
}

// getNodeIDs returns the cached IDs of node, and requests them if not cached. It's safe for concurrent use: the requests
// may be duplicated, but only the first response is cached.
func (client *Client) getNodeIDs() (*nodeIDs, error) {
	if client.nodeIDs != nil {
		if ids := client.nodeIDs.Load(); ids != nil {
			return ids, nil
		}
	}

	status, err := client.GetStatus()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get status")
	}

	ids := &nodeIDs{networkID: uint32(status.NetworkID), chainID: uint32(status.ChainID)}
	if client.nodeIDs == nil || client.nodeIDs.CompareAndSwap(nil, ids) {
		return ids, nil
	}
	return client.nodeIDs.Load(), nil
}

// GetNetworkIDCached returns chached networkID created when new client
func (client *Client) GetNetworkIDCached() uint32 {
	if client.networkID != nil {
		return *client.networkID
	}
	return client.nodeIDs.Load().networkID
}

// GetNetworkID returns networkID of connecting conflux node
func (client *Client) GetChainID() (uint32, error) {
	if client.chainID != nil {
		return *client.chainID, nil
	}

	ids, err := client.getNodeIDs()
	if err != nil {
		return 0, err
	}
	return ids.chainID, nil
}

// GetChainIDCached returns chached networkID created when new client
func (client *Client) GetChainIDCached() uint32 {
	if client.chainID != nil {
		return *client.chainID
	}
	return client.nodeIDs.Load().chainID
}

// GetEpochNumber returns the highest or specified epoch number.
func (client *Client) GetEpochNumber(epoch ...*types.Epoch) (epochNumber *hexutil.Big, err error) {
	realEpoch := get1stEpochIfy(epoch)
	err = client.wrappedCallRPC(&epochNumber, "cfx_epochNumber", realEpoch)
	if err != nil {
		epochNumber = nil
	}
	return
}

// GetBalance returns the balance of specified address at epoch.
func (client *Client) GetBalance(address types.Address, epoch ...*types.EpochOrBlockHash) (balance *hexutil.Big, err error) {
	realEpoch := get1stEpochOrBlockhashIfy(epoch)
	err = client.wrappedCallRPC(&balance, "cfx_getBalance", address, realEpoch)
	if err != nil {
		balance = nil
	}
	return
}

// GetCode returns the bytecode in HEX format of specified address at epoch.
func (client *Client) GetCode(address types.Address, epoch ...*types.EpochOrBlockHash) (code hexutil.Bytes, err error) {
	realEpoch := get1stEpochOrBlockhashIfy(epoch)
	err = client.wrappedCallRPC(&code, "cfx_getCode", address, realEpoch)
	return
}

// GetBlockSummaryByHash returns the block summary of specified blockHash
// If the block is not found, return nil.
func (client *Client) GetBlockSummaryByHash(blockHash types.Hash) (blockSummary *types.BlockSummary, err error) {
	err = client.wrappedCallRPC(&blockSummary, "cfx_getBlockByHash", blockHash, false)
	return
}

// GetBlockByHash returns the block of specified blockHash
// If the block is not found, return nil.
func (client *Client) GetBlockByHash(blockHash types.Hash) (block *types.Block, err error) {
	err = client.wrappedCallRPC(&block, "cfx_getBlockByHash", blockHash, true)
	return
}

// GetBlockSummaryByEpoch returns the block summary of specified epoch.
// If the epoch is invalid, return the concrete error.
func (client *Client) GetBlockSummaryByEpoch(epoch *types.Epoch) (blockSummary *types.BlockSummary, err error) {
	err = client.wrappedCallRPC(&blockSummary, "cfx_getBlockByEpochNumber", epoch, false)
	return
}

// GetBlockByHash returns the block of specified block number
func (client *Client) GetBlockByBlockNumber(blockNumer hexutil.Uint64) (block *types.Block, err error) {
	err = client.wrappedCallRPC(&block, "cfx_getBlockByBlockNumber", blockNumer, true)
	return
}

// GetBlockSummaryByBlockNumber returns the block summary of specified block number.
func (client *Client) GetBlockSummaryByBlockNumber(blockNumer hexutil.Uint64) (block *types.BlockSummary, err error) {
	err = client.wrappedCallRPC(&block, "cfx_getBlockByBlockNumber", blockNumer, false)
	return
}

// GetBlockByEpoch returns the block of specified epoch.
// If the epoch is invalid, return the concrete error.
func (client *Client) GetBlockByEpoch(epoch *types.Epoch) (block *types.Block, err error) {
	err = client.wrappedCallRPC(&block, "cfx_getBlockByEpochNumber", epoch, true)
	return
}

// GetBestBlockHash returns the current best block hash.
func (client *Client) GetBestBlockHash() (hash types.Hash, err error) {
	err = client.wrappedCallRPC(&hash, "cfx_getBestBlockHash")
	return
}

// GetRawBlockConfirmationRisk indicates the risk coefficient that
// the pivot block of the epoch where the block is located becomes a normal block.
// It will return nil if block not exist
func (client *Client) GetRawBlockConfirmationRisk(blockhash types.Hash) (risk *hexutil.Big, err error) {
	err = client.wrappedCallRPC(&risk, "cfx_getConfirmationRiskByHash", blockhash)
	return
}

// GetBlockConfirmationRisk indicates the probability that
// the pivot block of the epoch where the block is located becomes a normal block.
//
// it's (raw confirmation risk coefficient/ (2^256-1))
func (client *Client) GetBlockConfirmationRisk(blockHash types.Hash) (*big.Float, error) {
	risk, err := client.GetRawBlockConfirmationRisk(blockHash)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to cfx_getConfirmationRiskByHash %v", blockHash)
	}
	if risk == nil {
		return nil, nil
	}

	riskFloat := new(big.Float).SetInt(risk.ToInt())
	maxUint256Float := new(big.Float).SetInt(constants.MaxUint256)

	riskRate := new(big.Float).Quo(riskFloat, maxUint256Float)
	return riskRate, nil
}

// SendTransaction signs and sends transaction to conflux node and returns the transaction hash.
func (client *Client) SendTransaction(tx types.UnsignedTransaction) (types.Hash, error) {

	err := client.ApplyUnsignedTransactionDefault(&tx)
	if err != nil {
		return "", errors.Wrap(err, errMsgApplyTxValues)
	}

	//sign
	if client.AccountManager == nil {
		return "", errors.New("account manager not specified, see SetAccountManager")
	}

	rawData, err := client.AccountManager.SignTransaction(tx)
	if err != nil {
		return "", errors.Wrap(err, "failed to sign transaction")
	}

	//send raw tx
	txhash, err := client.SendRawTransaction(rawData)
	if err != nil {
		return "", errors.Wrapf(err, "failed to send transaction, tx hash = %v", crypto.Keccak256Hash(rawData))
	}
	return txhash, nil
}

// SendRawTransaction sends signed transaction and returns its hash.
func (client *Client) SendRawTransaction(rawData []byte) (hash types.Hash, err error) {
	tx := types.SignedTransaction{}
	if e := tx.Decode(rawData, client.GetChainIDCached()); e != nil {
		return "", errors.Wrap(e, "invalid raw transaction")
	}
	if tx.UnsignedTransaction.To != nil && tx.UnsignedTransaction.To.GetAddressType() == cfxaddress.AddressTypeUnknown {
		return "", errors.New("to address with unknown type is not allowed ")
	}

	err = client.wrappedCallRPC(&hash, "cfx_sendRawTransaction", hexutil.Encode(rawData))
	return
}

// SignEncodedTransactionAndSend signs RLP encoded transaction "encodedTx" by signature "r,s,v" and sends it to node,
// and returns responsed transaction.
func (client *Client) SignEncodedTransactionAndSend(encodedTx []byte, v byte, r, s []byte) (*types.Transaction, error) {
	tx := new(types.UnsignedTransaction)
	netwrokID, err := client.GetNetworkID()
	if err != nil {
		return nil, errors.Wrap(err, "failed to get networkID")
	}

	err = tx.Decode(encodedTx, netwrokID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to decode transaction")
	}
	// tx.From = from

	respondTx, err := client.signTransactionAndSend(tx, v, r, s)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to sign and send transaction %+v", tx)
	}

	return respondTx, nil
}

func (client *Client) signTransactionAndSend(tx *types.UnsignedTransaction, v byte, r, s []byte) (*types.Transaction, error) {
	rlp, err := tx.EncodeWithSignature(v, r, s)
	if err != nil {
		return nil, errors.Wrap(err, "failed to encode transaction with signature")
	}

	hash, err := client.SendRawTransaction(rlp)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to send transaction, tx hash = %v", crypto.Keccak256Hash(rlp))
	}

	respondTx, err := client.GetTransactionByHash(hash)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get transaction by hash %v", hash)
	}
	return respondTx, nil
}

// Call executes a message call transaction "request" at specified epoch,
// which is directly executed in the VM of the node, but never mined into the block chain
// and returns the contract execution result.
func (client *Client) Call(request types.CallRequest, epoch *types.EpochOrBlockHash) (result hexutil.Bytes, err error) {
	err = client.wrappedCallRPC(&result, "cfx_call", request, epoch)
	if err == nil {
		return
	}

	if rpcErr, err2 := utils.ToRpcError(err); err2 == nil {
		return result, rpcErr
	}

	return
}

// GetLogs returns logs that matching the specified filter.
func (client *Client) GetLogs(filter types.LogFilter) (logs []types.Log, err error) {
	err = client.wrappedCallRPC(&logs, "cfx_getLogs", filter)
	return
}

// GetTransactionByHash returns transaction for the specified txHash.
// If the transaction is not found, return nil.
func (client *Client) GetTransactionByHash(txHash types.Hash) (tx *types.Transaction, err error) {
	err = client.wrappedCallRPC(&tx, "cfx_getTransactionByHash", txHash)
	return
}

// EstimateGasAndCollateral excutes a message call "request"
// and returns the amount of the gas used and storage for collateral
func (client *Client) EstimateGasAndCollateral(request types.CallRequest, epoch ...*types.Epoch) (estimat types.Estimate, err error) {
	realEpoch := get1stEpochIfy(epoch)
	err = client.wrappedCallRPC(&estimat, "cfx_estimateGasAndCollateral", request, realEpoch)
	return
}

// GetBlocksByEpoch returns the blocks hash in the specified epoch.
func (client *Client) GetBlocksByEpoch(epoch *types.Epoch) (blockHashes []types.Hash, err error) {
	err = client.wrappedCallRPC(&blockHashes, "cfx_getBlocksByEpoch", epoch)
	return
}

// GetTransactionReceipt returns the receipt of specified transaction hash.
// If no receipt is found, return nil.
func (client *Client) GetTransactionReceipt(txHash types.Hash) (receipt *types.TransactionReceipt, err error) {
	err = client.wrappedCallRPC(&receipt, "cfx_getTransactionReceipt", txHash)
	return
}

// ===new rpc===

// GetAdmin returns admin of the given contract, it will return nil if contract not exist
func (client *Client) GetAdmin(contractAddress types.Address, epoch ...*types.Epoch) (admin *types.Address, err error) {
	realEpoch := get1stEpochIfy(epoch)
	err = client.wrappedCallRPC(&admin, "cfx_getAdmin", contractAddress, realEpoch)
	return
}

// GetSponsorInfo returns sponsor information of the given contract
func (client *Client) GetSponsorInfo(contractAddress types.Address, epoch ...*types.Epoch) (sponsor types.SponsorInfo, err error) {
	realEpoch := get1stEpochIfy(epoch)
	err = client.wrappedCallRPC(&sponsor, "cfx_getSponsorInfo", contractAddress, realEpoch)
	return
}

// GetStakingBalance returns balance of the given account.
func (client *Client) GetStakingBalance(account types.Address, epoch ...*types.Epoch) (balance *hexutil.Big, err error) {
	realEpoch := get1stEpochIfy(epoch)
	err = client.wrappedCallRPC(&balance, "cfx_getStakingBalance", account, realEpoch)
	return
}

// GetCollateralForStorage returns balance of the given account.
func (client *Client) GetCollateralForStorage(account types.Address, epoch ...*types.Epoch) (storage *hexutil.Big, err error) {
	realEpoch := get1stEpochIfy(epoch)
	err = client.wrappedCallRPC(&storage, "cfx_getCollateralForStorage", account, realEpoch)
	return
}

// GetStorageAt returns storage entries from a given contract.
func (client *Client) GetStorageAt(address types.Address, position *hexutil.Big, epoch ...*types.EpochOrBlockHash) (storageEntries hexutil.Bytes, err error) {
	realEpoch := get1stEpochOrBlockhashIfy(epoch)
	err = client.wrappedCallRPC(&storageEntries, "cfx_getStorageAt", address, position, realEpoch)
	return
}

// GetStorageRoot returns storage root of given address
func (client *Client) GetStorageRoot(address types.Address, epoch ...*types.Epoch) (storageRoot *types.StorageRoot, err error) {
	realEpoch := get1stEpochIfy(epoch)
	err = client.wrappedCallRPC(&storageRoot, "cfx_getStorageRoot", address, realEpoch)
	return
}

// GetBlockByHashWithPivotAssumption returns block with given hash and pivot chain assumption.
func (client *Client) GetBlockByHashWithPivotAssumption(blockHash types.Hash, pivotHash types.Hash, epoch hexutil.Uint64) (block types.Block, err error) {
	err = client.wrappedCallRPC(&block, "cfx_getBlockByHashWithPivotAssumption", blockHash, pivotHash, epoch)
	return
}

// CheckBalanceAgainstTransaction checks if user balance is enough for the transaction.
func (client *Client) CheckBalanceAgainstTransaction(accountAddress types.Address,
	contractAddress types.Address,
	gasLimit *hexutil.Big,
	gasPrice *hexutil.Big,
	storageLimit *hexutil.Big,
	epoch ...*types.Epoch) (response types.CheckBalanceAgainstTransactionResponse, err error) {
	realEpoch := get1stEpochIfy(epoch)
	err = client.wrappedCallRPC(&response,
		"cfx_checkBalanceAgainstTransaction", accountAddress, contractAddress,
		gasLimit, gasPrice, storageLimit, realEpoch)
	return
}

// GetSkippedBlocksByEpoch returns skipped block hashes of given epoch
func (client *Client) GetSkippedBlocksByEpoch(epoch *types.Epoch) (blockHashs []types.Hash, err error) {
	err = client.wrappedCallRPC(&blockHashs, "cfx_getSkippedBlocksByEpoch", epoch)
	return
}

// GetAccountInfo returns account related states of the given account
func (client *Client) GetAccountInfo(account types.Address, epoch ...*types.Epoch) (accountInfo types.AccountInfo, err error) {
	realEpoch := get1stEpochIfy(epoch)
	err = client.wrappedCallRPC(&accountInfo, "cfx_getAccount", account, realEpoch)
	return
}

// GetInterestRate returns interest rate of the given epoch
func (client *Client) GetInterestRate(epoch ...*types.Epoch) (intersetRate *hexutil.Big, err error) {
	realEpoch := get1stEpochIfy(epoch)
	err = client.wrappedCallRPC(&intersetRate, "cfx_getInterestRate", realEpoch)
	if err != nil {
		intersetRate = nil
	}
	return
}

// GetAccumulateInterestRate returns accumulate interest rate of the given epoch
func (client *Client) GetAccumulateInterestRate(epoch ...*types.Epoch) (intersetRate *hexutil.Big, err error) {
	realEpoch := get1stEpochIfy(epoch)
	err = client.wrappedCallRPC(&intersetRate, "cfx_getAccumulateInterestRate", realEpoch)
	if err != nil {
		intersetRate = nil
	}
	return
}

// GetBlockRewardInfo returns block reward information in an epoch
func (client *Client) GetBlockRewardInfo(epoch types.Epoch) (rewardInfo []types.RewardInfo, err error) {
	err = client.wrappedCallRPC(&rewardInfo, "cfx_getBlockRewardInfo", epoch)
	return
}

// GetClientVersion returns the client version as a string
func (client *Client) GetClientVersion() (clientVersion string, err error) {
	err = client.wrappedCallRPC(&clientVersion, "cfx_clientVersion")
	return
}

// GetDepositList returns deposit list of the given account.
func (client *Client) GetDepositList(address types.Address, epoch ...*types.Epoch) (depositInfos []types.DepositInfo, err error) {
	realEpoch := get1stEpochIfy(epoch)
	err = client.wrappedCallRPC(&depositInfos, "cfx_getDepositList", address, realEpoch)
	return
}

// GetVoteList returns vote list of the given account.
func (client *Client) GetVoteList(address types.Address, epoch ...*types.Epoch) (voteStakeInfos []types.VoteStakeInfo, err error) {
	realEpoch := get1stEpochIfy(epoch)
	err = client.wrappedCallRPC(&voteStakeInfos, "cfx_getVoteList", address, realEpoch)
	return
}

// GetSupplyInfo Return information about total token supply.
func (client *Client) GetSupplyInfo(epoch ...*types.Epoch) (info types.TokenSupplyInfo, err error) {
	realEpoch := get1stEpochIfy(epoch)
	err = client.wrappedCallRPC(&info, "cfx_getSupplyInfo", realEpoch)
	return
}

// GetPosRewardByEpoch returns pos rewarded in this epoch
func (client *Client) GetPoSRewardByEpoch(epoch types.Epoch) (reward *postypes.EpochReward, err error) {
	err = client.wrappedCallRPC(&reward, "cfx_getPoSRewardByEpoch", epoch)
	return
}

// GetFeeHistory returns transaction base fee per gas and effective priority fee per gas for the requested/supported epoch range.
func (client *Client) GetFeeHistory(blockCount types.HexOrDecimalUint64, lastEpoch types.Epoch, rewardPercentiles []float64) (feeHistory *types.FeeHistory, err error) {
	err = client.wrappedCallRPC(&feeHistory, "cfx_feeHistory", blockCount, lastEpoch, rewardPercentiles)
	return
}

func (client *Client) GetMaxPriorityFeePerGas() (maxPriorityFeePerGas *hexutil.Big, err error) {
	err = client.wrappedCallRPC(&maxPriorityFeePerGas, "cfx_maxPriorityFeePerGas")
	return
}

func (client *Client) GetFeeBurnt(epoch ...*types.Epoch) (info *hexutil.Big, err error) {
	err = client.wrappedCallRPC(&info, "cfx_getFeeBurnt", get1stEpochIfy(epoch))
	return
}

// CreateUnsignedTransaction creates an unsigned transaction by parameters,
// and the other fields will be set to values fetched from conflux node.
func (client *Client) CreateUnsignedTransaction(from types.Address, to types.Address, amount *hexutil.Big, data []byte) (types.UnsignedTransaction, error) {
	tx := new(types.UnsignedTransaction)
	tx.From = &from
	tx.To = &to
	tx.Value = amount
	tx.Data = data

	err := client.ApplyUnsignedTransactionDefault(tx)
	if err != nil {
		return types.UnsignedTransaction{}, errors.Wrap(err, errMsgApplyTxValues)
	}

	return *tx, nil
}

// ApplyUnsignedTransactionDefault set empty fields to value fetched from conflux node.
//
// The tx is not changed if it returns error, so that it can be sent by the client of another network or chain.
func (client *Client) ApplyUnsignedTransactionDefault(tx *types.UnsignedTransaction) error {
	completed := *tx
	if err := client.applyUnsignedTransactionDefault(&completed); err != nil {
		return err
	}
	*tx = completed
	return nil
}

func (client *Client) applyUnsignedTransactionDefault(tx *types.UnsignedTransaction) error {

	networkID, err := client.GetNetworkID()
	if err != nil {
		return errors.Wrap(err, "failed to get networkID")
	}

	chainID, err := client.GetChainID()
	if err != nil {
		return errors.Wrap(err, "failed to get chainID")
	}

	if client != nil {
		if tx.From == nil {
			//TODO: return error if client.AccountManager is nil?
			if client.AccountManager == nil {
				return errors.New("failed to get account manager")
			}
			if client.AccountManager != nil {
				defaultAccount, err := client.AccountManager.GetDefault()
				if err != nil {
					return errors.Wrap(err, "failed to get default account")
				}

				if defaultAccount == nil {
					return errors.New("no account found")
				}
				tx.From = defaultAccount
			}
		}
		*tx, err = addressutil.CompleteTransaction(*tx, networkID, chainID)
		if err != nil {
			return err
		}

		if tx.Nonce == nil {
			nonce, err := client.GetNextUsableNonce(*tx.From)
			if err != nil {
				return errors.Wrap(err, "failed to get nonce")
			}
			tmp := hexutil.Big(*nonce)
			tx.Nonce = &tmp
		}

		if tx.EpochHeight == nil {
			epoch, err := client.GetEpochNumber(types.EpochLatestState)
			if err != nil {
				return errors.Wrap(err, "failed to get the latest state epoch number")
			}
			tx.EpochHeight = types.NewUint64(epoch.ToInt().Uint64())
		}

		// The node rejects to estimate with maxPriorityFeePerGas only, so complete the dynamic fees before estimating.
		hasDynamicFees := tx.MaxFeePerGas != nil || tx.MaxPriorityFeePerGas != nil ||
			(tx.Type != nil && *tx.Type == types.TRANSACTION_TYPE_1559)
		if hasDynamicFees {
			if err := client.populateTxtypeAndGasPrice(tx); err != nil {
				return err
			}
		}

		// The gas and storage limit may be influnced by all fileds of transaction ,so set them at last step.
		if tx.StorageLimit == nil || tx.Gas == nil {
			callReq := new(types.CallRequest)
			callReq.FillByUnsignedTx(tx)

			sm, err := client.EstimateGasAndCollateral(*callReq)
			if err != nil {
				return errors.Wrapf(err, "failed to estimate gas and collateral, request = %+v", *callReq)
			}

			if tx.Gas == nil {
				tx.Gas = sm.GasLimit
			}

			if tx.StorageLimit == nil {
				tx.StorageLimit = types.NewUint64(sm.StorageCollateralized.ToInt().Uint64() * 10 / 9)
			}
		}

		if !hasDynamicFees {
			if err := client.populateTxtypeAndGasPrice(tx); err != nil {
				return err
			}
		}

		tx.ApplyDefault()
	}

	return nil
}

func (client *Client) populateTxtypeAndGasPrice(tx *types.UnsignedTransaction) error {
	if tx.GasPrice != nil && (tx.MaxFeePerGas != nil || tx.MaxPriorityFeePerGas != nil) {
		return errors.New("both gasPrice and (maxFeePerGas or maxPriorityFeePerGas) specified")
	}

	has1559 := tx.MaxFeePerGas != nil || tx.MaxPriorityFeePerGas != nil

	// they are lost after signing, so the gas price may be larger than the one accepted by user
	if has1559 && tx.Type != nil && *tx.Type != types.TRANSACTION_TYPE_1559 {
		return errors.Errorf("maxFeePerGas or maxPriorityFeePerGas specified for transaction of type %v", *tx.Type)
	}

	if tx.GasPrice != nil && (tx.Type == nil || *tx.Type == types.TRANSACTION_TYPE_LEGACY) {
		tx.Type = types.TRANSACTION_TYPE_LEGACY.Ptr()
		return nil
	}

	gasFeeData, err := client.getFeeData()
	if err != nil {
		return errors.Wrap(err, "failed to get fee data")
	}

	// set the txtype according to feeData
	// - if support1559, then set txtype to 2
	// - if not support1559
	// - - if has maxFeePerGas or maxPriorityFeePerGas, then return error
	// - - if contains accesslist, set txtype to 1
	// - - else set txtype to 0
	if tx.Type == nil {
		if gasFeeData.isSupport1559() {
			tx.Type = types.TRANSACTION_TYPE_1559.Ptr()
		} else {
			if has1559 {
				return errors.New("not support 1559 but (maxFeePerGas or maxPriorityFeePerGas) specified")
			}

			if tx.AccessList == nil {
				tx.Type = types.TRANSACTION_TYPE_LEGACY.Ptr()
			} else {
				tx.Type = types.TRANSACTION_TYPE_2930.Ptr()
			}
		}
	}

	// if txtype is DynamicFeeTxType that means support 1559, so if gasPrice is not nil, set max... to gasPrice
	if *tx.Type == types.TRANSACTION_TYPE_1559 {
		if tx.GasPrice != nil {
			tx.MaxFeePerGas = tx.GasPrice
			tx.MaxPriorityFeePerGas = types.NewBigIntByRaw(new(big.Int).Set(tx.GasPrice.ToInt()))
			tx.GasPrice = nil
			return nil
		}

		if (tx.MaxPriorityFeePerGas == nil || tx.MaxFeePerGas == nil) && !gasFeeData.isSupport1559() {
			return errors.New("not support 1559 but the type of transaction is 1559")
		}
		if tx.MaxPriorityFeePerGas == nil {
			tx.MaxPriorityFeePerGas = gasFeeData.maxPriorityFeePerGas
		}
		if tx.MaxFeePerGas == nil {
			// use the priority fee of tx, which may be specified by user and larger than the one of node
			maxFeePerGas := new(big.Int).Mul(gasFeeData.baseFeePerGas.ToInt(), big.NewInt(2))
			tx.MaxFeePerGas = types.NewBigIntByRaw(maxFeePerGas.Add(maxFeePerGas, tx.MaxPriorityFeePerGas.ToInt()))
		}
		if tx.MaxFeePerGas.ToInt().Cmp(tx.MaxPriorityFeePerGas.ToInt()) < 0 {
			return fmt.Errorf("maxFeePerGas (%v) < maxPriorityFeePerGas (%v)", tx.MaxFeePerGas, tx.MaxPriorityFeePerGas)
		}
		return nil
	}

	if tx.GasPrice != nil {
		return nil
	}

	tx.GasPrice = (*hexutil.Big)(gasFeeData.gasPrice)
	return nil
}

type gasFeeData struct {
	gasPrice             *hexutil.Big
	baseFeePerGas        *hexutil.Big
	maxPriorityFeePerGas *hexutil.Big
}

func (g gasFeeData) isSupport1559() bool {
	return g.maxPriorityFeePerGas != nil && g.baseFeePerGas != nil
}

func (client *Client) getFeeData() (*gasFeeData, error) {
	data := &gasFeeData{}

	gasPrice, err := client.GetGasPrice()
	if err != nil {
		return nil, err
	}
	data.gasPrice = gasPrice

	block, err := client.GetBlockByEpoch(types.EpochLatestState)
	if err != nil {
		return nil, err
	}
	if block == nil {
		return nil, errors.New("failed to get the latest state block, the response is null")
	}

	if block.BaseFeePerGas == nil {
		return data, nil
	}

	priorityFeePerGas, err := client.GetMaxPriorityFeePerGas()
	if err != nil {
		return nil, err
	}
	if priorityFeePerGas == nil {
		return nil, errors.New("failed to get max priority fee, the response is null")
	}

	data.baseFeePerGas, data.maxPriorityFeePerGas = block.BaseFeePerGas, priorityFeePerGas
	return data, nil
}

// DeployContract deploys a contract by abiJSON, bytecode and consturctor params.
// It returns a ContractDeployState instance which contains 3 channels for notifying when state changed.
func (client *Client) DeployContract(option *types.ContractDeployOption, abiJSON []byte,
	bytecode []byte, constroctorParams ...interface{}) *ContractDeployResult {

	doneChan := make(chan struct{})
	result := ContractDeployResult{DoneChannel: doneChan}

	go func() {

		defer func() {
			doneChan <- struct{}{}
			close(doneChan)
		}()

		//generate ABI
		var abi abi.ABI
		err := abi.UnmarshalJSON([]byte(abiJSON))
		if err != nil {
			result.Error = errors.Errorf("failed to unmarshal ABI: %+v", abiJSON)
			return
		}

		tx := new(types.UnsignedTransaction)
		if option != nil {
			tx.UnsignedTransactionBase = types.UnsignedTransactionBase(option.UnsignedTransactionBase)
		}

		//recreate contract bytecode with consturctor params
		if len(constroctorParams) > 0 {
			input, err := abi.Pack("", constroctorParams...)
			if err != nil {
				result.Error = errors.Wrapf(err, "failed to encode constructor with args %+v", constroctorParams)
				return
			}

			bytecode = append(bytecode, input...)
		}
		tx.Data = bytecode

		//deploy contract
		txhash, err := client.SendTransaction(*tx)
		if err != nil {
			result.Error = errors.Wrapf(err, "failed to send transaction, tx = %+v", tx)
			return
		}
		result.TransactionHash = &txhash

		// timeout := time.After(time.Duration(_timeoutIns) * time.Second)
		timeout := time.After(3600 * time.Second)
		if option != nil && option.Timeout != 0 {
			timeout = time.After(option.Timeout)
		}

		ticker := time.Tick(2000 * time.Millisecond)
		// Keep trying until we're time out or get a result or get an error
		for {
			select {
			// Got a timeout! fail with a timeout error
			case t := <-timeout:
				result.Error = errors.Errorf("deploy contract timeout, time = %v, txhash = %v", t, txhash)
				return
			// Got a tick
			case <-ticker:
				txReceipt, err := client.GetTransactionReceipt(txhash)
				if err != nil {
					result.Error = errors.Wrapf(err, "failed to get transaction receipt by hash %v", txhash)
					return
				}

				if txReceipt == nil {
					continue
				}

				// Neither failed nor skipped transactions create the contract
				if txReceipt.OutcomeStatus != 0 {
					reason := ""
					if txReceipt.TxExecErrorMsg != nil {
						reason = *txReceipt.TxExecErrorMsg
					}
					result.Error = errors.Errorf("transaction execution failed, outcome status %v, reason %v, hash = %v", uint64(txReceipt.OutcomeStatus), reason, txhash)
					return
				}

				if txReceipt.ContractCreated == nil {
					result.Error = errors.Errorf("no contract address in transaction receipt, hash = %v", txhash)
					return
				}

				result.DeployedContract = &Contract{abi, client, txReceipt.ContractCreated}
				return
			}
		}
	}()
	return &result
}

// GetContract creates a contract instance according to abi json and it's deployed address
func (client *Client) GetContract(abiJSON []byte, deployedAt *types.Address) (*Contract, error) {
	var abi abi.ABI
	err := abi.UnmarshalJSON([]byte(abiJSON))
	if err != nil {
		return nil, errors.Wrap(err, "failed unmarshal ABI")
	}

	contract := &Contract{abi, client, deployedAt}
	return contract, nil
}

// GetAccountPendingInfo gets transaction pending info by account address
func (client *Client) GetAccountPendingInfo(address types.Address) (pendignInfo *types.AccountPendingInfo, err error) {
	err = client.wrappedCallRPC(&pendignInfo, "cfx_getAccountPendingInfo", address)
	return
}

// GetAccountPendingTransactions get transaction pending info by account address
func (client *Client) GetAccountPendingTransactions(address types.Address, startNonce *hexutil.Big, limit *hexutil.Uint64) (pendingTxs types.AccountPendingTransactions, err error) {
	err = client.wrappedCallRPC(&pendingTxs, "cfx_getAccountPendingTransactions", address, startNonce, limit)
	return
}

// GetPoSEconomics returns accumulate interest rate of the given epoch
func (client *Client) GetPoSEconomics(epoch ...*types.Epoch) (posEconomics types.PoSEconomics, err error) {
	err = client.wrappedCallRPC(&posEconomics, "cfx_getPoSEconomics", get1stEpochIfy(epoch))
	return
}

// GetOpenedMethodGroups returns openning method groups
func (client *Client) GetOpenedMethodGroups() (openedGroups []string, err error) {
	err = client.wrappedCallRPC(&openedGroups, "cfx_openedMethodGroups")
	return
}

func (client *Client) GetParamsFromVote(epoch ...*types.Epoch) (info postypes.VoteParamsInfo, err error) {
	err = client.wrappedCallRPC(&info, "cfx_getParamsFromVote", get1stEpochIfy(epoch))
	return
}

func (client *Client) GetCollateralInfo(epoch ...*types.Epoch) (info types.StorageCollateralInfo, err error) {
	err = client.wrappedCallRPC(&info, "cfx_getCollateralInfo", get1stEpochIfy(epoch))
	return
}

// =====Debug RPC=====

func (client *Client) GetEpochReceipts(epoch types.EpochOrBlockHash, include_eth_recepits ...bool) (receipts [][]types.TransactionReceipt, err error) {
	return client.Debug().GetEpochReceipts(epoch, include_eth_recepits...)
}

// =======Batch=======

// batchCallAll sends all requests in a single batch, and returns error if any of them failed.
func (client *Client) batchCallAll(bes []rpc.BatchElem) error {
	if err := client.BatchCallRPC(bes); err != nil {
		return err
	}

	var first *rpc.BatchElem
	failed := 0
	for i := range bes {
		if bes[i].Error == nil {
			continue
		}
		if first == nil {
			first = &bes[i]
		}
		failed++
	}
	if first == nil {
		return nil
	}
	return errors.WithMessagef(first.Error, "%v of %v requests in batch failed, the first one is %v with params %v",
		failed, len(bes), first.Method, first.Args)
}

// batchGet requests the values of keys in a single batch, duplicated keys are requested once. The value is nil if node
// responds null. It returns nil map and error if any request failed.
func batchGet[K comparable, V any](client *Client, keys []K, method string, extraArgs ...interface{}) (map[K]*V, error) {
	values := make(map[K]*V)
	if len(keys) == 0 {
		return values, nil
	}

	requested := make(map[K]bool)
	uniqueKeys := make([]K, 0, len(keys))
	bes := make([]rpc.BatchElem, 0, len(keys))
	for _, key := range keys {
		if requested[key] {
			continue
		}
		requested[key] = true
		uniqueKeys = append(uniqueKeys, key)
		bes = append(bes, rpc.BatchElem{
			Method: method,
			Args:   append([]interface{}{key}, extraArgs...),
			Result: new(*V),
		})
	}

	if err := client.batchCallAll(bes); err != nil {
		return nil, err
	}

	for i, key := range uniqueKeys {
		values[key] = *bes[i].Result.(**V)
	}
	return values, nil
}

// batchGetBlockSummarys is same as batchGet, but the blocks not found are not in the result.
func batchGetBlockSummarys[K comparable](client *Client, keys []K, method string) (map[K]*types.BlockSummary, error) {
	blocks, err := batchGet[K, types.BlockSummary](client, keys, method, false)
	for key, block := range blocks {
		if block == nil {
			delete(blocks, key)
		}
	}
	return blocks, err
}

// BatchGetTxByHashes requests transaction informations in bulk by txhashes
//
// The value is nil if the transaction is not found. It returns nil map and error if any request failed, please use
// bulk.BulkCaller to get the result and error of each request.
func (client *Client) BatchGetTxByHashes(txhashes []types.Hash) (map[types.Hash]*types.Transaction, error) {
	return batchGet[types.Hash, types.Transaction](client, txhashes, "cfx_getTransactionByHash")
}

// BatchGetBlockSummarys requests block summary informations in bulk by blockhashes
//
// The blocks not found are not in the result. It returns nil map and error if any request failed, please use
// bulk.BulkCaller to get the result and error of each request.
func (client *Client) BatchGetBlockSummarys(blockhashes []types.Hash) (map[types.Hash]*types.BlockSummary, error) {
	return batchGetBlockSummarys(client, blockhashes, "cfx_getBlockByHash")
}

// BatchGetBlockSummarysByNumber requests block summary informations in bulk by blocknumbers
//
// The blocks not found are not in the result. It returns nil map and error if any request failed, please use
// bulk.BulkCaller to get the result and error of each request.
func (client *Client) BatchGetBlockSummarysByNumber(blocknumbers []hexutil.Uint64) (map[hexutil.Uint64]*types.BlockSummary, error) {
	return batchGetBlockSummarys(client, blocknumbers, "cfx_getBlockByBlockNumber")
}

// BatchGetRawBlockConfirmationRisk requests raw confirmation risk informations in bulk by blockhashes
//
// It returns nil map and error if any request failed, because an unknown risk must not be missed.
func (client *Client) BatchGetRawBlockConfirmationRisk(blockhashes []types.Hash) (map[types.Hash]*big.Int, error) {

	if len(blockhashes) == 0 {
		return make(map[types.Hash]*big.Int), nil
	}

	// get risks
	riskCache := make(map[types.Hash]*rpc.BatchElem)
	for i := range blockhashes {
		if riskCache[blockhashes[i]] == nil {
			var riskStr string
			be := rpc.BatchElem{
				Method: "cfx_getConfirmationRiskByHash",
				Args:   []interface{}{blockhashes[i]},
				Result: &riskStr,
			}
			riskCache[blockhashes[i]] = &be
		}
	}

	bes := make([]rpc.BatchElem, 0, len(riskCache))
	for _, v := range riskCache {
		bes = append(bes, *v)
	}

	// the risk is unknown if failed to request, it must not be regarded as no risk
	if err := client.batchCallAll(bes); err != nil {
		return nil, err
	}

	// get block summary of blockhashes without risk
	noRiskBlockhashes := make([]types.Hash, 0)
	for _, bh := range blockhashes {
		be := riskCache[bh]
		if len(*be.Result.(*string)) == 0 {
			noRiskBlockhashes = append(noRiskBlockhashes, bh)
		}
	}

	hashToBlocksummaryMap := make(map[types.Hash]*types.BlockSummary)
	if len(noRiskBlockhashes) > 0 {
		var err error
		hashToBlocksummaryMap, err = client.BatchGetBlockSummarys(noRiskBlockhashes)
		if err != nil {
			return nil, err
		}
	}

	hashToRiskMap := make(map[types.Hash]*big.Int)
	for _, bh := range blockhashes {
		be := riskCache[bh]
		riskStr := *be.Result.(*string)
		if len(riskStr) == 0 {
			blkSummary := hashToBlocksummaryMap[bh]
			if blkSummary != nil && blkSummary.EpochNumber != nil {
				hashToRiskMap[bh] = big.NewInt(0)
			} else {
				hashToRiskMap[bh] = constants.MaxUint256
			}
			continue
		}
		risk, err := hexutil.DecodeBig(riskStr)
		if err != nil {
			return nil, err
		}
		hashToRiskMap[bh] = risk
	}
	return hashToRiskMap, nil
}

// BatchGetBlockConfirmationRisk acquires confirmation risk informations in bulk by blockhashes
//
// It returns nil map and error if any request failed, because an unknown risk must not be missed.
func (client *Client) BatchGetBlockConfirmationRisk(blockhashes []types.Hash) (map[types.Hash]*big.Float, error) {
	hashToRiskMap, err := client.BatchGetRawBlockConfirmationRisk(blockhashes)
	if err != nil {
		return nil, err
	}

	hashToRevertRateMap := make(map[types.Hash]*big.Float)
	for bh, risk := range hashToRiskMap {
		hashToRevertRateMap[bh] = utils.CalcBlockConfirmationRisk(risk)
	}
	return hashToRevertRateMap, nil
}

// === pub/sub ===

// SubscribeNewHeads subscribes all new block headers participating in the consensus.
func (client *Client) SubscribeNewHeads(channel chan types.BlockHeader) (*rpc.ClientSubscription, error) {
	return client.Subscribe(client.getContext(), "cfx", channel, "newHeads")
}

// SubscribeEpochs subscribes consensus results: the total order of blocks, as expressed by a sequence of epochs. Currently subscriptionEpochType only support "latest_mined" and "latest_state"
func (client *Client) SubscribeEpochs(channel chan types.WebsocketEpochResponse, subscriptionEpochType ...types.Epoch) (*rpc.ClientSubscription, error) {
	if len(subscriptionEpochType) > 0 {
		return client.Subscribe(client.getContext(), "cfx", channel, "epochs", subscriptionEpochType[0].String())
	}
	return client.Subscribe(client.getContext(), "cfx", channel, "epochs")
}

// SubscribeLogs subscribes all logs matching a certain filter, in order.
func (client *Client) SubscribeLogs(channel chan types.SubscriptionLog, filter types.LogFilter) (*rpc.ClientSubscription, error) {
	params, err := client.genRPCParams(filter)
	if err != nil {
		return nil, err
	}
	return client.Subscribe(client.getContext(), "cfx", channel, "logs", params[0])
}

// SubscribeNewHeadsWitReconn subscribes all new block headers participating in the consensus.
// It will auto re-subscribe if lost connect.
func (client *Client) SubscribeNewHeadsWitReconn(channel chan types.BlockHeader) *rpc.ReconnClientSubscription {
	return client.SubscribeWithReconn(client.getContext(), "cfx", channel, "newHeads")
}

// SubscribeEpochsWithReconn subscribes consensus results: the total order of blocks, as expressed by a sequence of epochs. Currently subscriptionEpochType only support "latest_mined" and "latest_state"
// It will auto re-subscribe if lost connect.
func (client *Client) SubscribeEpochsWithReconn(channel chan types.WebsocketEpochResponse, subscriptionEpochType ...types.Epoch) *rpc.ReconnClientSubscription {
	if len(subscriptionEpochType) > 0 {
		return client.SubscribeWithReconn(client.getContext(), "cfx", channel, "epochs", subscriptionEpochType[0].String())
	}
	return client.SubscribeWithReconn(client.getContext(), "cfx", channel, "epochs")
}

// SubscribeLogs subscribes all logs matching a certain filter, in order.
// It will auto re-subscribe if lost connect.
//
// The error of checking the network of addresses is reported by the subscription, and it's checked again when re-subscribing.
func (client *Client) SubscribeLogsWithReconn(channel chan types.SubscriptionLog, filter types.LogFilter) *rpc.ReconnClientSubscription {
	if params, err := client.genRPCParams(filter); err == nil {
		return client.SubscribeWithReconn(client.getContext(), "cfx", channel, "logs", params[0])
	}
	return client.SubscribeWithReconn(client.getContext(), "cfx", channel, "logs", uncheckedLogFilter{client, filter})
}

// uncheckedLogFilter is checked and completed when it's marshalled, which happens in every subscribe request.
type uncheckedLogFilter struct {
	client *Client
	filter types.LogFilter
}

func (f uncheckedLogFilter) MarshalJSON() ([]byte, error) {
	params, err := f.client.genRPCParams(f.filter)
	if err != nil {
		return nil, err
	}
	return json.Marshal(params[0])
}

// === helper methods ===

// WaitForTransationBePacked returns transaction when it is packed
func (client *Client) WaitForTransationBePacked(txhash types.Hash, duration time.Duration) (*types.Transaction, error) {
	// fmt.Printf("wait for transaction %v be packed\n", txhash)
	if duration == 0 {
		duration = time.Second
	}

	var tx *types.Transaction
	for {
		time.Sleep(duration)
		var err error
		tx, err = client.GetTransactionByHash(txhash)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to get transaction by hash %v", txhash)
		}

		if tx.Status != nil {
			// fmt.Printf("transaction is packed:%+v\n\n", JsonFmt(tx))
			break
		}
	}
	return tx, nil
}

// WaitForTransationReceipt waits for transaction receipt valid
func (client *Client) WaitForTransationReceipt(txhash types.Hash, duration time.Duration) (*types.TransactionReceipt, error) {
	// fmt.Printf("wait for transaction %v be packed\n", txhash)
	timeout := time.Duration(24 * time.Hour)
	pass := time.Duration(0)

	if duration == 0 {
		duration = time.Second
	}

	var txReceipt *types.TransactionReceipt
	for {
		time.Sleep(duration)
		var err error
		txReceipt, err = client.GetTransactionReceipt(txhash)
		if err != nil {
			return nil, errors.Wrap(err, "failed to get transaction receipt")
		}

		if txReceipt != nil {
			break
		}

		pass += duration
		if pass > timeout {
			return nil, sdkerrors.ErrTimeout
		}
	}
	return txReceipt, nil
}

func (client *Client) GetNextUsableNonce(user types.Address) (nonce *hexutil.Big, err error) {
	hexNonce, err := client.TxPool().NextNonce(user)
	if err != nil {
		hexNonce, err = client.GetNextNonce(user)
		if err != nil {
			return nil, errors.WithStack(err)
		}
	}
	return hexNonce, nil
}

// ======== private methods=============

func (client *Client) wrappedCallRPC(result interface{}, method string, args ...interface{}) error {
	fmtedArgs, err := client.genRPCParams(args...)
	if err != nil {
		return errors.WithStack(err)
	}
	return client.CallRPC(result, method, fmtedArgs...)
}

// genRPCParams completes the network of addresses in args. The trailing nil args are omitted to use the default values of
// node, and the others are kept as null because params are positional. It never changes the addresses of args.
func (client *Client) genRPCParams(args ...interface{}) ([]interface{}, error) {
	for len(args) > 0 && utils.IsNil(args[len(args)-1]) {
		args = args[:len(args)-1]
	}

	params := make([]interface{}, 0, len(args))
	for _, arg := range args {
		if utils.IsNil(arg) {
			params = append(params, nil)
			continue
		}
		// the network is not needed, and the provider may only support filters and subscriptions
		if filter, ok := arg.(types.LogFilter); ok && len(filter.Address) == 0 {
			params = append(params, arg)
			continue
		}

		networkID, err := client.GetNetworkID()
		if err != nil {
			return nil, errors.Wrap(err, "failed to get networkID")
		}

		arg, err = addressutil.CompleteParam(arg, networkID)
		if err != nil {
			return nil, err
		}
		params = append(params, arg)
	}
	return params, nil
}

func get1stEpochIfy(epoch []*types.Epoch) *types.Epoch {
	var realEpoch *types.Epoch
	if len(epoch) > 0 {
		realEpoch = epoch[0]
	}
	return realEpoch
}

func get1stEpochOrBlockhashIfy(epoch []*types.EpochOrBlockHash) *types.EpochOrBlockHash {
	var realEpoch *types.EpochOrBlockHash
	if len(epoch) > 0 {
		realEpoch = epoch[0]
	}
	return realEpoch
}

func get1stBoolIfy(values []bool) bool {
	value := false
	if len(values) > 0 {
		value = values[0]
	}
	return value
}

func get1stU64Ify(values []hexutil.Uint64) *hexutil.Uint64 {
	if len(values) > 0 {
		_value := values[0]
		return &_value
	}
	return nil
}

func (c *ClientOption) genProviderOption() *providers.Option {
	o := &providers.Option{
		RequestTimeout:       c.RequestTimeout,
		RetryCount:           c.RetryCount,
		RetryInterval:        c.RetryInterval,
		MaxConnectionPerHost: c.MaxConnectionPerHost,
		Logger:               c.Logger,
	}

	if c.CircuitBreakerOption != nil {
		o.CircuitBreaker = providers.NewDefaultCircuitBreaker(*c.CircuitBreakerOption)
	}

	return o
}
