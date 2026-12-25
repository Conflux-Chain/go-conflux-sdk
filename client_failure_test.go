package sdk

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Conflux-Chain/go-conflux-sdk/constants"
	"github.com/Conflux-Chain/go-conflux-sdk/internal/mockrpc"
	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	rpc "github.com/openweb3/go-rpc-provider"
	providers "github.com/openweb3/go-rpc-provider/provider_wrapper"
	"github.com/stretchr/testify/assert"
)

func TestBatchGetConfirmationRiskWhenNodeFails(t *testing.T) {
	good := types.Hash("0x1111111111111111111111111111111111111111111111111111111111111111")
	bad := types.Hash("0x2222222222222222222222222222222222222222222222222222222222222222")

	node := mockrpc.New(t, 1, 1)
	node.Handle("cfx_getConfirmationRiskByHash", func(params []json.RawMessage) (interface{}, error) {
		if string(params[0]) == `"`+bad.String()+`"` {
			return nil, errors.New("node is busy")
		}
		return "0x10", nil
	})
	// the block exists, so the risk was regarded as 0
	node.Return("cfx_getBlockByHash", map[string]interface{}{"hash": bad, "epochNumber": "0x64"})
	client := MustNewClient(node.URL)

	risks, err := client.BatchGetRawBlockConfirmationRisk([]types.Hash{good})
	assert.NoError(t, err)
	assert.Equal(t, big.NewInt(16), risks[good])

	_, err = client.BatchGetRawBlockConfirmationRisk([]types.Hash{good, bad})
	assert.ErrorContains(t, err, "node is busy")
	assert.ErrorContains(t, err, bad.String())

	_, err = client.BatchGetBlockConfirmationRisk([]types.Hash{good, bad})
	assert.Error(t, err)
}

func TestBatchGetConfirmationRiskWhenNoRisk(t *testing.T) {
	block := types.Hash("0x1111111111111111111111111111111111111111111111111111111111111111")
	node := mockrpc.New(t, 1, 1)
	node.Return("cfx_getConfirmationRiskByHash", nil)
	node.Return("cfx_getBlockByHash", nil)
	client := MustNewClient(node.URL)

	risks, err := client.BatchGetRawBlockConfirmationRisk([]types.Hash{block})
	assert.NoError(t, err)
	assert.Equal(t, constants.MaxUint256, risks[block])
}

func TestSendTransactionErrorWithoutRawData(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	node.Handle("cfx_sendRawTransaction", func([]json.RawMessage) (interface{}, error) {
		return nil, errors.New("rejected by node")
	})
	client := MustNewClient(node.URL)
	am := NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1)
	client.SetAccountManager(am)

	tx := newTxForSign(am.List()[0])
	raw, err := am.SignTransaction(tx)
	assert.NoError(t, err)

	_, err = client.SendTransaction(tx)
	assert.ErrorContains(t, err, "rejected by node")
	assert.ErrorContains(t, err, crypto.Keccak256Hash(raw).Hex())
	assert.NotContains(t, err.Error(), hex.EncodeToString(raw))
}

func TestBatchGetWhenNotFoundOrNodeFails(t *testing.T) {
	missing := types.Hash("0x1111111111111111111111111111111111111111111111111111111111111111")
	bad := types.Hash("0x2222222222222222222222222222222222222222222222222222222222222222")
	exist := types.Hash("0x3333333333333333333333333333333333333333333333333333333333333333")

	node := mockrpc.New(t, 1, 1)
	respond := func(params []json.RawMessage) (interface{}, error) {
		switch string(params[0]) {
		case `"` + bad.String() + `"`, `"0x2"`:
			return nil, errors.New("node is busy")
		case `"` + exist.String() + `"`, `"0x3"`:
			return map[string]interface{}{"hash": exist, "nonce": "0x5"}, nil
		}
		return nil, nil
	}
	for _, method := range []string{"cfx_getTransactionByHash", "cfx_getBlockByHash", "cfx_getBlockByBlockNumber"} {
		node.Handle(method, respond)
	}
	client := MustNewClient(node.URL)

	txs, err := client.BatchGetTxByHashes([]types.Hash{missing, exist})
	assert.NoError(t, err)
	assert.Len(t, txs, 2)
	assert.Nil(t, txs[missing])
	assert.Equal(t, exist, txs[exist].Hash)

	// no partial result, and duplicated hashes are requested once
	txs, err = client.BatchGetTxByHashes([]types.Hash{exist, bad, missing, exist, bad})
	assert.ErrorContains(t, err, "1 of 3 requests")
	assert.ErrorContains(t, err, "node is busy")
	assert.ErrorContains(t, err, bad.String())
	assert.Nil(t, txs)

	blocks, err := client.BatchGetBlockSummarys([]types.Hash{missing, exist, exist})
	assert.NoError(t, err)
	assert.Len(t, blocks, 1)
	assert.Equal(t, exist, blocks[exist].Hash)
	blocks, err = client.BatchGetBlockSummarys([]types.Hash{missing, bad, exist})
	assert.ErrorContains(t, err, bad.String())
	assert.Nil(t, blocks)

	blocksByNumber, err := client.BatchGetBlockSummarysByNumber([]hexutil.Uint64{1, 3})
	assert.NoError(t, err)
	assert.Len(t, blocksByNumber, 1)
	assert.Equal(t, exist, blocksByNumber[3].Hash)
	blocksByNumber, err = client.BatchGetBlockSummarysByNumber([]hexutil.Uint64{1, 2, 3})
	assert.ErrorContains(t, err, "node is busy")
	assert.Nil(t, blocksByNumber)

	// the inner request of block failed
	node.Return("cfx_getConfirmationRiskByHash", nil)
	risks, err := client.BatchGetRawBlockConfirmationRisk([]types.Hash{exist})
	assert.NoError(t, err)
	assert.Len(t, risks, 1)
	risks, err = client.BatchGetRawBlockConfirmationRisk([]types.Hash{exist, bad})
	assert.ErrorContains(t, err, "node is busy")
	assert.Nil(t, risks)
	rates, err := client.BatchGetBlockConfirmationRisk([]types.Hash{exist, bad})
	assert.Error(t, err)
	assert.Nil(t, rates)
}

func TestBatchGetWhenDisconnected(t *testing.T) {
	node, err := url.Parse(mockrpc.New(t, 1, 1).URL)
	assert.NoError(t, err)
	server := httptest.NewServer(httputil.NewSingleHostReverseProxy(node))
	client := MustNewClient(server.URL)
	server.Close()

	hashes := []types.Hash{"0x1111111111111111111111111111111111111111111111111111111111111111"}
	txs, err := client.BatchGetTxByHashes(hashes)
	assert.Error(t, err)
	assert.Nil(t, txs)
	blocks, err := client.BatchGetBlockSummarys(hashes)
	assert.Error(t, err)
	assert.Nil(t, blocks)
	risks, err := client.BatchGetRawBlockConfirmationRisk(hashes)
	assert.Error(t, err)
	assert.Nil(t, risks)
}

func TestNilParamsKeepPosition(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	var received string
	record := func(params []json.RawMessage) (interface{}, error) {
		data, err := json.Marshal(params)
		received = string(data)
		return nil, err
	}
	node.Handle("cfx_getStorageAt", record)
	node.Handle("cfx_getAccountPendingTransactions", record)
	client := MustNewClient(node.URL)
	address := cfxaddress.MustNewFromHex("0x8000000000000000000000000000000000000001", 1)
	quoted := `"` + address.String() + `"`

	_, err := client.GetStorageAt(address, nil, types.NewEpochOrBlockHashWithEpoch(types.NewEpochNumberUint64(77)))
	assert.NoError(t, err)
	assert.Equal(t, "["+quoted+`,null,"0x4d"]`, received)

	_, err = client.GetStorageAt(address, types.NewBigInt(1))
	assert.NoError(t, err)
	assert.Equal(t, "["+quoted+`,"0x1"]`, received)

	limit := hexutil.Uint64(5)
	_, err = client.GetAccountPendingTransactions(address, nil, &limit)
	assert.NoError(t, err)
	assert.Equal(t, "["+quoted+`,null,"0x5"]`, received)

	_, err = client.GetAccountPendingTransactions(address, nil, nil)
	assert.NoError(t, err)
	assert.Equal(t, "["+quoted+"]", received)
}

func TestRejectOtherNetwork(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	node.Return("cfx_getBalance", "0x1")
	node.Return("cfx_call", "0x")
	sent := 0
	node.Handle("cfx_sendRawTransaction", func([]json.RawMessage) (interface{}, error) {
		sent++
		return "0x1111111111111111111111111111111111111111111111111111111111111111", nil
	})
	client := MustNewClient(node.URL)
	am := NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1)
	client.SetAccountManager(am)

	account := am.List()[0]
	mainnet := cfxaddress.MustNewFromHex(account.GetHexAddress(), 1029)

	_, err := client.GetBalance(account)
	assert.NoError(t, err)
	_, err = client.GetBalance(mainnet)
	assert.ErrorContains(t, err, "mismatch")
	_, err = client.Call(types.CallRequest{To: &account}, nil)
	assert.NoError(t, err)
	_, err = client.Call(types.CallRequest{To: &mainnet}, nil)
	assert.ErrorContains(t, err, "to address")

	_, err = client.SendTransaction(newTxForSign(account))
	assert.NoError(t, err)
	assert.Equal(t, 1, sent)

	// the last one is 1 if it's truncated to 32 bits
	var tx types.UnsignedTransaction
	for _, chainID := range []uint64{1029, 1<<32 + 1} {
		tx = newTxForSign(account)
		tx.ChainID = types.NewUint(uint(chainID))
		_, err = client.SendTransaction(tx)
		assert.ErrorContains(t, err, "chain ID")
	}
	tx = newTxForSign(account)
	tx.To = &mainnet
	_, err = client.SendTransaction(tx)
	assert.ErrorContains(t, err, "to address")
	tx = newTxForSign(account)
	tx.From = &mainnet
	_, err = client.SendTransaction(tx)
	assert.ErrorContains(t, err, "from address")
	assert.Equal(t, 1, sent)
}

// All requests with addresses are checked, and the addresses without network are completed.
func TestRejectOtherNetworkInAllRequests(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	var received string
	for _, method := range []string{"cfx_getLogs", "cfx_newFilter", "trace_filter", "cfx_call", "cfx_estimateGasAndCollateral", "txpool_nextNonce",
		"txpool_transactionByAddressAndNonce", "txpool_pendingNonceRange", "txpool_accountPendingInfo", "txpool_accountPendingTransactions",
		"txpool_accountTransactions"} {
		node.Handle(method, func(params []json.RawMessage) (interface{}, error) {
			data, err := json.Marshal(params)
			received = string(data)
			return nil, err
		})
	}
	client := MustNewClient(node.URL)

	hexAddress := "0x8000000000000000000000000000000000000001"
	testnet, mainnet := cfxaddress.MustNewFromHex(hexAddress, 1), cfxaddress.MustNewFromHex(hexAddress, 1029)
	requests := map[string]func(address types.Address) error{
		"GetLogs": func(address types.Address) error {
			addresses := []types.Address{testnet, address}
			_, err := client.GetLogs(types.LogFilter{Address: addresses})
			assert.Equal(t, address, addresses[1])
			return err
		},
		"NewFilter": func(address types.Address) error {
			_, err := client.Filter().NewFilter(types.LogFilter{Address: []types.Address{address}})
			return err
		},
		"FilterTraces from": func(address types.Address) error {
			_, err := client.Trace().FilterTraces(types.TraceFilter{FromAddress: []types.Address{address}})
			return err
		},
		"FilterTraces to": func(address types.Address) error {
			_, err := client.Trace().FilterTraces(types.TraceFilter{ToAddress: []types.Address{address}})
			return err
		},
		"Call": func(address types.Address) error {
			accessList := types.AccessList{{Address: address}}
			_, err := client.Call(types.CallRequest{AccessList: accessList}, nil)
			assert.Equal(t, address, accessList[0].Address)
			return err
		},
		"EstimateGasAndCollateral": func(address types.Address) error {
			_, err := client.EstimateGasAndCollateral(types.CallRequest{AccessList: types.AccessList{{Address: address}}})
			return err
		},
		"NextNonce": func(address types.Address) error { _, err := client.TxPool().NextNonce(address); return err },
		"TransactionByAddressAndNonce": func(address types.Address) error {
			_, err := client.TxPool().TransactionByAddressAndNonce(address, types.NewBigInt(1))
			return err
		},
		"PendingNonceRange":  func(address types.Address) error { _, err := client.TxPool().PendingNonceRange(address); return err },
		"AccountPendingInfo": func(address types.Address) error { _, err := client.TxPool().AccountPendingInfo(address); return err },
		"AccountPendingTransactions": func(address types.Address) error {
			_, err := client.TxPool().AccountPendingTransactions(address, nil, nil)
			return err
		},
		"TxpoolGetAccountTransactions": func(address types.Address) error {
			_, err := client.Debug().TxpoolGetAccountTransactions(address)
			return err
		},
	}
	for name, request := range requests {
		received = ""
		request(cfxaddress.MustNewFromHex(hexAddress))
		assert.Contains(t, received, testnet.String(), name)
		assert.NotContains(t, received, "net0:", name)

		received = ""
		assert.ErrorContains(t, request(mainnet), "mismatch", name)
		assert.Empty(t, received, name)
	}

	_, err := client.SubscribeLogs(make(chan types.SubscriptionLog), types.LogFilter{Address: []types.Address{mainnet}})
	assert.ErrorContains(t, err, "mismatch")
}

type mockLogsNode struct {
	failures int32 // the times cfx_getStatus fails
	filters  chan string
}

func (n *mockLogsNode) GetStatus() (map[string]string, error) {
	if atomic.AddInt32(&n.failures, -1) >= 0 {
		return nil, errors.New("node is busy")
	}
	return map[string]string{"chainId": "0x1", "networkId": "0x1"}, nil
}

func (n *mockLogsNode) Logs(ctx context.Context, filter json.RawMessage) (*rpc.Subscription, error) {
	n.filters <- string(filter)
	notifier, _ := rpc.NotifierFromContext(ctx)
	return notifier.CreateSubscription(), nil
}

// The filter must not be sent before it's checked, even if failed to get the network at first.
func TestSubscribeLogsWithReconnChecksNetwork(t *testing.T) {
	subscribe := func(failures int32, address types.Address) (*mockLogsNode, *rpc.ReconnClientSubscription) {
		node := &mockLogsNode{failures: failures, filters: make(chan string, 10)}
		server := rpc.NewServer()
		assert.NoError(t, server.RegisterName("cfx", node))
		httpServer := httptest.NewServer(server.WebsocketHandler([]string{"*"}))
		t.Cleanup(httpServer.Close)
		t.Cleanup(server.Stop)

		provider, err := providers.NewBaseProvider(context.Background(), "ws"+strings.TrimPrefix(httpServer.URL, "http"))
		assert.NoError(t, err)
		client, err := NewClientWithProvider(provider)
		assert.NoError(t, err)
		sub := client.SubscribeLogsWithReconn(make(chan types.SubscriptionLog), types.LogFilter{Address: []types.Address{address}})
		return node, sub
	}
	receiveErr := func(sub *rpc.ReconnClientSubscription) string {
		select {
		case err := <-sub.Err():
			return err.Error()
		case <-time.After(10 * time.Second):
			return "timeout"
		}
	}
	hexAddress := "0x8000000000000000000000000000000000000001"
	testnet := cfxaddress.MustNewFromHex(hexAddress, 1)

	// failed before subscribing and in the first subscribe request, and completed when retrying
	node, sub := subscribe(2, cfxaddress.MustNewFromHex(hexAddress))
	assert.Contains(t, receiveErr(sub), "node is busy")
	select {
	case filter := <-node.filters:
		assert.Contains(t, filter, testnet.String())
	case <-time.After(10 * time.Second):
		t.Error("not subscribed")
	}

	node, sub = subscribe(0, cfxaddress.MustNewFromHex(hexAddress, 1029))
	assert.Contains(t, receiveErr(sub), "mismatch")
	assert.Empty(t, node.filters)
}

// The access list is signed without network, so it must be checked before.
func TestSendTransactionChecksAccessList(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	var sent hexutil.Bytes
	node.Handle("cfx_sendRawTransaction", func(params []json.RawMessage) (interface{}, error) {
		return "0x1111111111111111111111111111111111111111111111111111111111111111", json.Unmarshal(params[0], &sent)
	})
	node.Return("cfx_maxPriorityFeePerGas", "0x1")
	node.Return("cfx_getBlockByEpochNumber", map[string]string{"baseFeePerGas": "0x1"})
	client := MustNewClient(node.URL)
	am := NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1)
	client.SetAccountManager(am)

	for networkID, ok := range map[uint32]bool{0: true, 1: true, 1029: false} {
		sent = nil
		address := cfxaddress.MustNewFromHex("0x8000000000000000000000000000000000000001", networkID)
		tx := newTxForSign(am.List()[0])
		tx.Type, tx.AccessList = types.TRANSACTION_TYPE_2930.Ptr(), types.AccessList{{Address: address}}
		_, err := client.SendTransaction(tx)
		assert.Equal(t, address, tx.AccessList[0].Address)
		if !ok {
			assert.ErrorContains(t, err, "access list")
			assert.Empty(t, sent)
			continue
		}
		assert.NoError(t, err)
		signed := types.SignedTransaction{}
		assert.NoError(t, signed.Decode(sent, 1))
		assert.Equal(t, address.GetHexAddress(), signed.UnsignedTransaction.AccessList[0].Address.GetHexAddress())
	}
}

func TestPopulateDynamicFees(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	node.Return("cfx_getBlockByEpochNumber", map[string]string{"baseFeePerGas": "0xa"})
	node.Return("cfx_maxPriorityFeePerGas", "0x3")
	client := MustNewClient(node.URL)
	from := cfxaddress.MustNewFromHex("0x1000000000000000000000000000000000000001", 1)
	apply := func(txType *types.TransactionType, maxFee, priorityFee *hexutil.Big) (types.UnsignedTransaction, error) {
		tx := newTxForSign(from)
		tx.Type, tx.GasPrice, tx.MaxFeePerGas, tx.MaxPriorityFeePerGas = txType, nil, maxFee, priorityFee
		return tx, client.ApplyUnsignedTransactionDefault(&tx)
	}
	dynamic := types.TRANSACTION_TYPE_1559.Ptr()

	for _, c := range []struct{ maxFee, priorityFee, expectMaxFee, expectPriorityFee *hexutil.Big }{
		{nil, nil, types.NewBigInt(23), types.NewBigInt(3)},
		{nil, types.NewBigInt(25), types.NewBigInt(45), types.NewBigInt(25)},
		{types.NewBigInt(9), nil, types.NewBigInt(9), types.NewBigInt(3)},
		{types.NewBigInt(9), types.NewBigInt(4), types.NewBigInt(9), types.NewBigInt(4)},
	} {
		for _, txType := range []*types.TransactionType{nil, dynamic} {
			tx, err := apply(txType, c.maxFee, c.priorityFee)
			assert.NoError(t, err)
			assert.Equal(t, dynamic, tx.Type)
			assert.Nil(t, tx.GasPrice)
			assert.Equal(t, c.expectMaxFee, tx.MaxFeePerGas)
			assert.Equal(t, c.expectPriorityFee, tx.MaxPriorityFeePerGas)
		}
	}

	// the gas is estimated with the fees specified by user, which are completed because the node requires maxFeePerGas
	var estimated types.CallRequest
	node.Handle("cfx_estimateGasAndCollateral", func(params []json.RawMessage) (interface{}, error) {
		estimated = types.CallRequest{}
		return map[string]string{"gasLimit": "0x5208", "gasUsed": "0x5208", "storageCollateralized": "0x0"}, json.Unmarshal(params[0], &estimated)
	})
	for _, priorityFee := range []*hexutil.Big{nil, types.NewBigInt(25)} {
		tx := newTxForSign(from)
		tx.Gas, tx.GasPrice, tx.MaxPriorityFeePerGas = nil, nil, priorityFee
		assert.NoError(t, client.ApplyUnsignedTransactionDefault(&tx))
		assert.Equal(t, dynamic, tx.Type)
		assert.Equal(t, priorityFee, estimated.MaxPriorityFeePerGas)
		if priorityFee != nil {
			assert.Equal(t, types.NewUint64(2), estimated.TransactionType)
			assert.Equal(t, types.NewBigInt(45), estimated.MaxFeePerGas)
		}
	}

	tx := newTxForSign(from)
	tx.Gas, tx.Type = nil, dynamic
	assert.NoError(t, client.ApplyUnsignedTransactionDefault(&tx))
	assert.Nil(t, estimated.GasPrice)
	assert.Equal(t, types.NewUint64(2), estimated.TransactionType)
	assert.Equal(t, []*hexutil.Big{types.NewBigInt(1), types.NewBigInt(1)}, []*hexutil.Big{estimated.MaxFeePerGas, estimated.MaxPriorityFeePerGas})

	// the request may be reused for another transaction
	legacy := newTxForSign(from)
	var reused, expect types.CallRequest
	reused.FillByUnsignedTx(&tx)
	assert.Equal(t, types.NewUint64(2), reused.TransactionType)
	reused.FillByUnsignedTx(&legacy)
	expect.FillByUnsignedTx(&legacy)
	assert.Equal(t, expect, reused)

	// the dynamic fees are not ignored silently by other types
	estimated = types.CallRequest{}
	for _, txType := range []*types.TransactionType{types.TRANSACTION_TYPE_LEGACY.Ptr(), types.TRANSACTION_TYPE_2930.Ptr()} {
		for _, fees := range [][]*hexutil.Big{{types.NewBigInt(9), nil}, {nil, types.NewBigInt(4)}} {
			rejected := newTxForSign(from)
			rejected.Type, rejected.Gas, rejected.GasPrice = txType, nil, nil
			rejected.MaxFeePerGas, rejected.MaxPriorityFeePerGas = fees[0], fees[1]
			original := rejected
			assert.ErrorContains(t, client.ApplyUnsignedTransactionDefault(&rejected), "for transaction of type")
			assert.Equal(t, original, rejected)
			assert.Equal(t, types.CallRequest{}, estimated)
		}
	}

	// return error instead of panic
	node.Return("cfx_maxPriorityFeePerGas", nil)
	_, err := apply(dynamic, nil, nil)
	assert.ErrorContains(t, err, "null")
	node.Return("cfx_getBlockByEpochNumber", map[string]string{})
	_, err = apply(dynamic, nil, nil)
	assert.ErrorContains(t, err, "not support 1559")
	node.Return("cfx_getBlockByEpochNumber", nil)
	_, err = apply(dynamic, nil, nil)
	assert.ErrorContains(t, err, "null")
}

func TestNetworkAndChainIDAreCachedBySingleRequest(t *testing.T) {
	node := mockrpc.New(t, 1029, 1029)
	requests := 0
	node.Handle("cfx_getStatus", func([]json.RawMessage) (interface{}, error) {
		requests++
		return map[string]string{"chainId": "0x2", "networkId": "0x3"}, nil
	})

	provider, err := providers.NewBaseProvider(context.Background(), node.URL)
	assert.NoError(t, err)
	newClient := func() *Client {
		requests = 0
		client, err := NewClientWithProvider(provider)
		assert.NoError(t, err)
		return client
	}
	check := func(client *Client, expectNetworkID, expectChainID uint32) {
		networkID, err := client.GetNetworkID()
		assert.NoError(t, err)
		chainID, err := client.GetChainID()
		assert.NoError(t, err)
		assert.Equal(t, []uint32{expectNetworkID, expectChainID}, []uint32{networkID, chainID})
		assert.Equal(t, 1, requests)
	}

	check(newClient(), 3, 2)
	// the specified ones are kept
	client := newClient()
	client.SetChainId(9)
	check(client, 3, 9)
	client = newClient()
	client.SetNetworkId(9)
	check(client, 9, 2)

	// the cache is shared by copies, but the specified ones are not
	client = newClient()
	copied := client.WithContext(context.Background())
	copied.SetChainId(9)
	check(copied, 3, 9)
	check(client, 3, 2)
	assert.Equal(t, uint32(2), client.GetChainIDCached())
	assert.Equal(t, uint32(9), copied.GetChainIDCached())
}

func TestNodeIDsConcurrently(t *testing.T) {
	node := mockrpc.New(t, 1029, 1029)
	var requests int32
	node.Handle("cfx_getStatus", func([]json.RawMessage) (interface{}, error) {
		if atomic.AddInt32(&requests, 1) == 1 {
			return nil, errors.New("node is busy")
		}
		return map[string]string{"chainId": "0x2", "networkId": "0x3"}, nil
	})
	provider, err := providers.NewBaseProvider(context.Background(), node.URL)
	assert.NoError(t, err)
	client, err := NewClientWithProvider(provider)
	assert.NoError(t, err)

	// the error is not cached
	_, err = client.GetChainID()
	assert.Error(t, err)

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := client
			if i%2 == 0 {
				c = client.WithContext(context.Background())
			}
			networkID, err := c.GetNetworkID()
			assert.NoError(t, err)
			chainID, err := c.GetChainID()
			assert.NoError(t, err)
			assert.Equal(t, []uint32{3, 2}, []uint32{networkID, chainID})
		}(i)
	}
	wg.Wait()
}

// The provider may only support filters.
func TestLogFilterWithoutAddressNeedsNoStatus(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	node.Handle("cfx_getStatus", func([]json.RawMessage) (interface{}, error) { return nil, errors.New("not supported") })
	node.Return("cfx_newFilter", "0x1")
	node.Return("cfx_getLogs", []types.Log{})
	provider, err := providers.NewBaseProvider(context.Background(), node.URL)
	assert.NoError(t, err)
	client, err := NewClientWithProvider(provider)
	assert.NoError(t, err)

	filter := types.LogFilter{Topics: [][]types.Hash{{"0x1111111111111111111111111111111111111111111111111111111111111111"}}}
	_, err = client.Filter().NewFilter(filter)
	assert.NoError(t, err)
	_, err = client.GetLogs(filter)
	assert.NoError(t, err)
	// it's rejected by the provider because http doesn't support subscription
	_, err = client.SubscribeLogs(make(chan types.SubscriptionLog), filter)
	assert.ErrorIs(t, err, rpc.ErrNotificationsUnsupported)

	filter.Address = []types.Address{cfxaddress.MustNewFromHex("0x8000000000000000000000000000000000000001", 1)}
	_, err = client.Filter().NewFilter(filter)
	assert.ErrorContains(t, err, "not supported")
}

// The addresses of users must not be changed, otherwise a request rejected by the client of a wrong network
// can't be sent by the right one.
func TestRejectedRequestCanBeRetried(t *testing.T) {
	var mainnetNode *mockrpc.Node
	newClient := func(id uint32) *Client {
		node := mockrpc.New(t, id, id)
		if id == 1029 {
			mainnetNode = node
		} else {
			node.Return("txpool_nextNonce", "0x7")
		}
		node.Return("cfx_call", "0x")
		node.Return("cfx_estimateGasAndCollateral", map[string]string{"gasLimit": "0x5208", "gasUsed": "0x5208", "storageCollateralized": "0x0"})
		node.Return("cfx_sendRawTransaction", "0x1111111111111111111111111111111111111111111111111111111111111111")
		client := MustNewClient(node.URL)
		client.SetAccountManager(NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, id))
		return client
	}
	mainnet, testnet := newClient(1029), newClient(1)

	account := testnet.AccountManager.(*PrivatekeyAccountManager).List()[0]
	from := cfxaddress.MustNewFromHex(account.GetHexAddress())
	to := cfxaddress.MustNewFromHex("0x8000000000000000000000000000000000000001", 1)
	originalFrom, originalTo := from, to

	request := types.CallRequest{From: &from, To: &to}
	tx := newTxForSign(from)
	tx.From, tx.To, tx.ChainID = &from, &to, nil
	for _, send := range []func(client *Client) error{
		func(client *Client) error { _, err := client.Call(request, nil); return err },
		func(client *Client) error { _, err := client.EstimateGasAndCollateral(request); return err },
		func(client *Client) error { _, err := client.SendTransaction(tx); return err },
		func(client *Client) error { return client.ApplyUnsignedTransactionDefault(&tx) },
	} {
		assert.ErrorContains(t, send(mainnet), "to address")
		assert.NoError(t, send(testnet))
		assert.Equal(t, originalFrom, from)
		assert.Equal(t, originalTo, to)
	}
	assert.Equal(t, account.String(), tx.From.String())

	// the transaction is not changed if failed to get any default value
	unbound := types.UnsignedTransaction{To: &from}
	unbound.From, unbound.GasPrice = &from, types.NewBigInt(1)
	for _, nonce := range []*hexutil.Big{nil, types.NewBigInt(0)} {
		tx := unbound
		tx.Nonce = nonce
		original := tx
		mainnetNode.Handle("cfx_estimateGasAndCollateral", func([]json.RawMessage) (interface{}, error) { return nil, errors.New("node is busy") })
		assert.Error(t, mainnet.ApplyUnsignedTransactionDefault(&tx))
		assert.Equal(t, original, tx)
		assert.NoError(t, testnet.ApplyUnsignedTransactionDefault(&tx))
		assert.Equal(t, account.String(), tx.From.String())
		assert.Equal(t, uint(1), uint(*tx.ChainID))
	}

	// the default account is not set to the rejected transaction
	tx.From = nil
	assert.Error(t, mainnet.ApplyUnsignedTransactionDefault(&tx))
	assert.Nil(t, tx.From)
}

func TestSignRejectsSenderOfOtherNetwork(t *testing.T) {
	key := "0x0101010101010101010101010101010101010101010101010101010101010101"
	keystore := NewAccountManager(t.TempDir(), 1)
	account, err := keystore.ImportKey(key, "123")
	assert.NoError(t, err)
	assert.NoError(t, keystore.Unlock(account, "123"))

	for _, am := range []AccountManagerOperator{keystore, NewPrivatekeyAccountManager([]string{key}, 1)} {
		for networkID, ok := range map[uint32]bool{0: true, 1: true, 1029: false} {
			tx := newTxForSign(cfxaddress.MustNewFromHex(account.GetHexAddress(), networkID))
			_, err1 := am.SignTransaction(tx)
			_, err2 := am.SignAndEcodeTransactionWithPassphrase(tx, "123")
			_, err3 := am.SignTransactionWithPassphrase(tx, "123")
			_, _, _, err4 := am.Sign(tx, "123")
			for _, err := range []error{err1, err2, err3, err4} {
				if ok {
					assert.NoError(t, err)
				} else {
					assert.ErrorContains(t, err, "mismatch")
				}
			}
		}
	}
}
