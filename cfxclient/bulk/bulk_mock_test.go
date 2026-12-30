package bulk_test

import (
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"strings"
	"testing"

	sdk "github.com/Conflux-Chain/go-conflux-sdk"
	"github.com/Conflux-Chain/go-conflux-sdk/bind"
	"github.com/Conflux-Chain/go-conflux-sdk/cfxclient/bulk"
	standardcontract "github.com/Conflux-Chain/go-conflux-sdk/contract_meta/standard_contract"
	"github.com/Conflux-Chain/go-conflux-sdk/internal/mockrpc"
	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/assert"
)

var contractAddress = cfxaddress.MustNewFromHex("0x8000000000000000000000000000000000000001", 1)

func TestBulkCallerClearOutputHandlers(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	node.Return("cfx_call", "0x01")
	node.Return("cfx_getCode", "0x6080")
	caller := bulk.NewBulkCaller(sdk.MustNewClient(node.URL))

	count := 0
	handler := func([]byte) error { count++; return nil }

	callErr := new(error)
	caller.Customer().ContractCall(types.CallRequest{To: &contractAddress}, nil, handler, callErr)
	assert.NoError(t, caller.Execute())
	assert.NoError(t, *callErr)
	assert.Equal(t, 1, count)

	// the handler of the previous round must not handle the result of the new round
	caller.Clear()
	code, codeErr := caller.GetCode(contractAddress)
	assert.NoError(t, caller.Execute())
	assert.NoError(t, *codeErr)
	assert.Equal(t, "0x6080", code.String())
	assert.Equal(t, 1, count)

	// new handlers still work after clear
	caller.Clear()
	caller.Customer().ContractCall(types.CallRequest{To: &contractAddress}, nil, handler, callErr)
	assert.NoError(t, caller.Execute())
	assert.Equal(t, 2, count)
}

// BulkCaller tells the requests failed from the ones responded null.
func TestBulkCallerErrorOfEachRequest(t *testing.T) {
	missing := types.Hash("0x1111111111111111111111111111111111111111111111111111111111111111")
	bad := types.Hash("0x2222222222222222222222222222222222222222222222222222222222222222")
	exist := types.Hash("0x3333333333333333333333333333333333333333333333333333333333333333")

	node := mockrpc.New(t, 1, 1)
	respond := func(params []json.RawMessage) (interface{}, error) {
		switch string(params[0]) {
		case `"` + bad.String() + `"`:
			return nil, errors.New("node is busy")
		case `"` + exist.String() + `"`:
			return map[string]interface{}{"hash": exist}, nil
		}
		return nil, nil
	}
	for _, method := range []string{"cfx_getTransactionByHash", "cfx_getTransactionReceipt", "cfx_getBlockByHash", "cfx_getConfirmationRiskByHash", "cfx_call"} {
		node.Handle(method, respond)
	}

	caller := bulk.NewBulkCaller(sdk.MustNewClient(node.URL))
	existTx, existErr := caller.GetTransactionByHash(exist)
	_, badErr := caller.GetTransactionByHash(bad)
	_, missingErr := caller.GetTransactionByHash(missing)
	_, receiptErr := caller.GetTransactionReceipt(missing)
	_, summaryErr := caller.GetBlockSummaryByHash(missing)
	_, blockErr := caller.GetBlockByHash(missing)
	_, riskErr := caller.GetRawBlockConfirmationRisk(missing)
	callErr := new(error)
	caller.Customer().ContractCall(types.CallRequest{To: &contractAddress}, nil, func([]byte) error {
		t.Error("null must not be decoded")
		return nil
	}, callErr)

	assert.NoError(t, caller.Execute())
	assert.NoError(t, *existErr)
	assert.Equal(t, exist, existTx.Hash)
	assert.ErrorContains(t, *badErr, "node is busy")
	for _, err := range []*error{missingErr, receiptErr, summaryErr, blockErr, riskErr, callErr} {
		assert.ErrorIs(t, *err, bulk.ErrNullResponse)
	}
}

// The result is still filled if the request is executed again after the node responded null.
func TestBulkCallerExecuteAgainAfterNull(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	node.Return("cfx_getConfirmationRiskByHash", nil)
	caller := bulk.NewBulkCaller(sdk.MustNewClient(node.URL))

	risk, riskErr := caller.GetRawBlockConfirmationRisk("0x1111111111111111111111111111111111111111111111111111111111111111")
	assert.NoError(t, caller.Execute())
	assert.ErrorIs(t, *riskErr, bulk.ErrNullResponse)

	node.Return("cfx_getConfirmationRiskByHash", "0x5")
	assert.NoError(t, caller.Execute())
	assert.NoError(t, *riskErr)
	assert.Equal(t, "0x5", risk.String())
}

// Results are filled after executing, so all of them must be pointers.
func TestBulkCallerResultsArePointers(t *testing.T) {
	caller := bulk.NewBulkCaller(sdk.MustNewClient(mockrpc.New(t, 1, 1).URL))
	for _, namespace := range []interface{}{caller.Cfx(), caller.Debug(), caller.Trace(), caller.Pos(), caller.Txpool()} {
		typ := reflect.TypeOf(namespace)
		for i := 0; i < typ.NumMethod(); i++ {
			method := typ.Method(i)
			if method.Name == "Execute" {
				continue
			}
			for j := 0; j < method.Type.NumOut(); j++ {
				assert.Equal(t, reflect.Ptr, method.Type.Out(j).Kind(), "%v.%v returns %v", typ, method.Name, method.Type.Out(j))
			}
		}
	}
}

func TestBulkCallerFillsLists(t *testing.T) {
	const hash = "0x1111111111111111111111111111111111111111111111111111111111111111"
	trace := map[string]interface{}{"type": "call", "action": map[string]interface{}{}, "transactionHash": hash}
	receipt := map[string]interface{}{"transactionHash": hash}

	// each node response is a list with the only element, and get returns a field of it
	tests := []struct {
		method  string
		request func(caller *bulk.BulkCaller) (interface{}, *error)
		element interface{}
		get     func(first interface{}) string
		expect  string
	}{
		{"cfx_getLogs", func(c *bulk.BulkCaller) (interface{}, *error) { return c.GetLogs(types.LogFilter{}) },
			map[string]interface{}{"address": contractAddress, "topics": []string{hash}, "data": "0x01"},
			func(v interface{}) string { return v.(types.Log).Topics[0].String() }, hash},
		{"cfx_getBlocksByEpoch", func(c *bulk.BulkCaller) (interface{}, *error) { return c.GetBlocksByEpoch(types.EpochLatestState) },
			hash, func(v interface{}) string { return string(v.(types.Hash)) }, hash},
		{"cfx_getSkippedBlocksByEpoch", func(c *bulk.BulkCaller) (interface{}, *error) {
			return c.GetSkippedBlocksByEpoch(types.EpochLatestState)
		}, hash, func(v interface{}) string { return string(v.(types.Hash)) }, hash},
		{"cfx_getBlockRewardInfo", func(c *bulk.BulkCaller) (interface{}, *error) {
			return c.GetBlockRewardInfo(*types.EpochLatestState)
		}, map[string]interface{}{"blockHash": hash, "author": contractAddress, "totalReward": "0x5"},
			func(v interface{}) string { return v.(types.RewardInfo).TotalReward.String() }, "0x5"},
		{"cfx_getDepositList", func(c *bulk.BulkCaller) (interface{}, *error) { return c.GetDepositList(contractAddress) },
			map[string]interface{}{"amount": "0x6"},
			func(v interface{}) string { return v.(types.DepositInfo).Amount.String() }, "0x6"},
		{"cfx_getVoteList", func(c *bulk.BulkCaller) (interface{}, *error) { return c.GetVoteList(contractAddress) },
			map[string]interface{}{"amount": "0x7"},
			func(v interface{}) string { return v.(types.VoteStakeInfo).Amount.String() }, "0x7"},
		{"cfx_openedMethodGroups", func(c *bulk.BulkCaller) (interface{}, *error) { return c.GetOpenedMethodGroups() },
			"cfx", func(v interface{}) string { return v.(string) }, "cfx"},
		{"cfx_getEpochReceipts", func(c *bulk.BulkCaller) (interface{}, *error) {
			return c.Debug().GetEpochReceipts(*types.NewEpochOrBlockHashWithEpoch(types.EpochLatestState))
		}, []interface{}{receipt}, func(v interface{}) string { return v.([]types.TransactionReceipt)[0].TransactionHash.String() }, hash},
		{"trace_filter", func(c *bulk.BulkCaller) (interface{}, *error) { return c.Trace().FilterTraces(types.TraceFilter{}) },
			trace, func(v interface{}) string { return v.(types.LocalizedTrace).TransactionHash.String() }, hash},
		{"trace_transaction", func(c *bulk.BulkCaller) (interface{}, *error) { return c.Trace().GetTransactionTraces(hash) },
			trace, func(v interface{}) string { return v.(types.LocalizedTrace).TransactionHash.String() }, hash},
	}

	for _, test := range tests {
		t.Run(test.method, func(t *testing.T) {
			node := mockrpc.New(t, 1, 1)
			caller := bulk.NewBulkCaller(sdk.MustNewClient(node.URL))
			result, resultErr := test.request(caller)
			length := func() int { return reflect.Indirect(reflect.ValueOf(result)).Len() }

			node.Return(test.method, []interface{}{test.element})
			assert.NoError(t, caller.Execute())
			assert.NoError(t, *resultErr)
			if assert.Equal(t, 1, length()) {
				first := reflect.Indirect(reflect.ValueOf(result)).Index(0).Interface()
				assert.Equal(t, test.expect, test.get(first))
			}

			// an empty list is not an error
			node.Return(test.method, []interface{}{})
			assert.NoError(t, caller.Execute())
			assert.NoError(t, *resultErr)
			assert.Equal(t, 0, length())
		})
	}
}

func TestBulkCallerNullOfLists(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	node.Return("cfx_getLogs", nil)
	node.Return("trace_transaction", nil)
	node.Return("trace_filter", nil)
	caller := bulk.NewBulkCaller(sdk.MustNewClient(node.URL))

	_, logsErr := caller.GetLogs(types.LogFilter{})
	txTraces, txTracesErr := caller.Trace().GetTransactionTraces("0x1111111111111111111111111111111111111111111111111111111111111111")
	// the node responds null if no trace matches
	filtered, filteredErr := caller.Trace().FilterTraces(types.TraceFilter{})
	for _, traces := range []int{0, 1, 0} {
		if traces > 0 {
			node.Return("trace_transaction", []interface{}{map[string]interface{}{"type": "call", "action": map[string]interface{}{}}})
			node.Return("trace_filter", []interface{}{map[string]interface{}{"type": "call", "action": map[string]interface{}{}}})
		} else {
			node.Return("trace_transaction", nil)
			node.Return("trace_filter", nil)
		}
		assert.NoError(t, caller.Execute())
		assert.ErrorIs(t, *logsErr, bulk.ErrNullResponse)
		assert.NoError(t, *filteredErr)
		assert.Len(t, *filtered, traces)
		if traces > 0 {
			assert.NoError(t, *txTracesErr)
			assert.Len(t, *txTraces, traces)
		} else {
			assert.ErrorIs(t, *txTracesErr, bulk.ErrNullResponse)
		}
	}
}

func TestBulkSenderNonceOfAddressAliases(t *testing.T) {
	node := mockrpc.New(t, 1029, 1029)
	// the node rejects addresses of other networks
	requests := make(map[string]int)
	respond := func(method string, result interface{}) {
		node.Handle(method, func(params []json.RawMessage) (interface{}, error) {
			requests[method]++
			if !strings.HasPrefix(string(params[0]), `"cfx:`) {
				return nil, errors.New("invalid network")
			}
			return result, nil
		})
	}
	respond("cfx_getNextNonce", "0x7")
	respond("txpool_nextNonce", "0x7")
	respond("cfx_getAccountPendingTransactions", map[string]interface{}{"pendingCount": "0x0", "pendingTransactions": []string{}})
	client := sdk.MustNewClient(node.URL)
	am := sdk.NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1029)
	client.SetAccountManager(am)

	account := am.List()[0]
	withoutNetwork := cfxaddress.MustNewFromHex(account.GetHexAddress())
	assert.NotEqual(t, account.String(), withoutNetwork.String())

	newTx := func(from cfxaddress.Address, nonce *big.Int) *types.UnsignedTransaction {
		to := cfxaddress.MustNewFromHex(contractAddress.GetHexAddress(), 1029)
		tx := &types.UnsignedTransaction{To: &to}
		tx.From, tx.Gas, tx.StorageLimit = &from, types.NewBigInt(21000), types.NewUint64(0)
		if nonce != nil {
			tx.Nonce = types.NewBigInt(nonce.Uint64())
		}
		return tx
	}

	for _, source := range []types.NonceType{types.NONCE_TYPE_AUTO, types.NONCE_TYPE_NONCE, types.NONCE_TYPE_PENDING_NONCE} {
		sender := bulk.NewBulkSender(*client)
		sender.AppendTransaction(newTx(account, nil)).
			AppendTransaction(newTx(withoutNetwork, nil)).
			AppendTransaction(newTx(withoutNetwork, big.NewInt(9))).
			AppendTransaction(newTx(account, nil))

		txs, err := sender.PopulateTransactions(source)
		assert.NoError(t, err)

		var nonces []uint64
		for _, tx := range txs {
			nonces = append(nonces, tx.Nonce.ToInt().Uint64())
		}
		assert.Equal(t, []uint64{7, 8, 9, 10}, nonces)
		assert.Equal(t, 1, requests["cfx_getNextNonce"])
		assert.Equal(t, 1, requests["txpool_nextNonce"])
		requests = make(map[string]int)
	}
}

func TestBulkSenderUsesNetworkOfClient(t *testing.T) {
	// the chain of node is different from the one specified by user
	node := mockrpc.New(t, 1029, 1029)
	node.Return("cfx_getNextNonce", "0x7")
	node.Return("txpool_nextNonce", "0x7")
	client := sdk.MustNewClient(node.URL)
	client.SetChainId(1)
	client.SetNetworkId(1)
	am := sdk.NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1)
	client.SetAccountManager(am)

	populate := func(update func(tx *types.UnsignedTransaction)) (*types.UnsignedTransaction, error) {
		to := contractAddress
		tx := &types.UnsignedTransaction{To: &to}
		tx.Gas, tx.StorageLimit = types.NewBigInt(21000), types.NewUint64(0)
		update(tx)
		_, err := bulk.NewBulkSender(*client).AppendTransaction(tx).PopulateTransactions(types.NONCE_TYPE_NONCE)
		return tx, err
	}

	tx, err := populate(func(tx *types.UnsignedTransaction) {})
	assert.NoError(t, err)
	assert.Equal(t, uint(1), uint(*tx.ChainID))

	_, err = populate(func(tx *types.UnsignedTransaction) { tx.ChainID = types.NewUint(1) })
	assert.NoError(t, err)

	mainnetAccount := cfxaddress.MustNewFromHex(am.List()[0].GetHexAddress(), 1029)
	mainnetContract := cfxaddress.MustNewFromHex(contractAddress.GetHexAddress(), 1029)
	_, err = populate(func(tx *types.UnsignedTransaction) { tx.ChainID = types.NewUint(1029) })
	assert.ErrorContains(t, err, "chain ID")
	_, err = populate(func(tx *types.UnsignedTransaction) { tx.From = &mainnetAccount })
	assert.ErrorContains(t, err, "from address")
	_, err = populate(func(tx *types.UnsignedTransaction) { tx.To = &mainnetContract })
	assert.ErrorContains(t, err, "to address")

	// no transaction is changed if any of them is rejected
	withoutNetwork := cfxaddress.MustNewFromHex(contractAddress.GetHexAddress())
	original := withoutNetwork
	valid, invalid := &types.UnsignedTransaction{To: &withoutNetwork}, &types.UnsignedTransaction{To: &mainnetContract}
	_, err = bulk.NewBulkSender(*client).AppendTransaction(valid).AppendTransaction(invalid).PopulateTransactions(types.NONCE_TYPE_NONCE)
	assert.ErrorContains(t, err, "1th transaction: invalid to address")
	assert.Nil(t, valid.From)
	assert.Equal(t, original, withoutNetwork)

	// the default account is checked too
	client.SetAccountManager(sdk.NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1029))
	_, err = populate(func(tx *types.UnsignedTransaction) {})
	assert.ErrorContains(t, err, "from address")
}

// The transactions may be changed after populated.
func TestBulkSenderChecksNetworkBeforeSigning(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	node.Return("cfx_getNextNonce", "0x7")
	node.Return("txpool_nextNonce", "0x7")
	sent := 0
	node.Handle("cfx_sendRawTransaction", func([]json.RawMessage) (interface{}, error) {
		sent++
		return "0x1111111111111111111111111111111111111111111111111111111111111111", nil
	})
	client := sdk.MustNewClient(node.URL)
	am := sdk.NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1)
	client.SetAccountManager(am)
	mainnetAccount := cfxaddress.MustNewFromHex(am.List()[0].GetHexAddress(), 1029)
	mainnetContract := cfxaddress.MustNewFromHex(contractAddress.GetHexAddress(), 1029)

	testCases := []struct {
		update func(tx *types.UnsignedTransaction)
		err    string
	}{
		{func(tx *types.UnsignedTransaction) {}, ""},
		{func(tx *types.UnsignedTransaction) { tx.To = &mainnetContract }, "1th transaction: invalid to address"},
		{func(tx *types.UnsignedTransaction) { tx.From = &mainnetAccount }, "1th transaction: invalid from address"},
		{func(tx *types.UnsignedTransaction) { tx.ChainID = types.NewUint(1029) }, "1th transaction: chain ID mismatch"},
		{func(tx *types.UnsignedTransaction) { tx.AccessList = types.AccessList{{Address: mainnetContract}} }, "1th transaction: invalid address in access list"},
	}
	for _, tc := range testCases {
		sent = 0
		sender := bulk.NewBulkSender(*client)
		for i := 0; i < 2; i++ {
			to := contractAddress
			tx := &types.UnsignedTransaction{To: &to}
			tx.Gas, tx.StorageLimit = types.NewBigInt(21000), types.NewUint64(0)
			sender.AppendTransaction(tx)
		}
		txs, err := sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
		assert.NoError(t, err)
		tc.update(txs[1])

		hashes, _, err := sender.SignAndSend()
		if tc.err == "" {
			assert.NoError(t, err)
			assert.Len(t, hashes, 2)
			assert.Equal(t, 2, sent)
			continue
		}
		assert.ErrorContains(t, err, tc.err)
		assert.Equal(t, 0, sent)
	}
}

// The transactions are not changed if failed to populate, so that they can be sent by the client of another network.
func TestBulkSenderKeepsTransactionsWhenFailed(t *testing.T) {
	key := "0x0101010101010101010101010101010101010101010101010101010101010101"
	newSender := func(id uint32, methods ...string) *bulk.BulkSender {
		node := mockrpc.New(t, id, id)
		for _, method := range methods {
			node.Return(method, "0x7")
		}
		client := sdk.MustNewClient(node.URL)
		client.SetAccountManager(sdk.NewPrivatekeyAccountManager([]string{key}, id))
		return bulk.NewBulkSender(*client)
	}

	to := cfxaddress.MustNewFromHex(contractAddress.GetHexAddress())
	tx := &types.UnsignedTransaction{To: &to}
	tx.Gas, tx.StorageLimit = types.NewBigInt(21000), types.NewUint64(0)
	original := *tx

	_, err := newSender(1029).AppendTransaction(tx).PopulateTransactions(types.NONCE_TYPE_NONCE)
	assert.Error(t, err)
	assert.Equal(t, original, *tx)

	// the transaction appended several times has the same nonce
	txs, err := newSender(1, "cfx_getNextNonce", "txpool_nextNonce").AppendTransaction(tx).AppendTransaction(tx).PopulateTransactions(types.NONCE_TYPE_NONCE)
	assert.NoError(t, err)
	assert.Equal(t, uint(1), uint(*tx.ChainID))
	assert.Equal(t, uint64(7), tx.Nonce.ToInt().Uint64())
	assert.Same(t, tx, txs[1])
}

// newNodeRecordingNonces returns a node which reverts when estimating, and the nonces of transactions sent to it.
func newNodeRecordingNonces(t *testing.T) (*mockrpc.Node, *[]uint64) {
	nonces := new([]uint64)
	node := mockrpc.New(t, 1, 1)
	node.Return("cfx_getNextNonce", "0x7")
	node.Return("txpool_nextNonce", "0x9")
	node.Return("cfx_getAccountPendingTransactions", map[string]interface{}{"pendingCount": "0x0", "pendingTransactions": []string{}})
	node.Handle("cfx_estimateGasAndCollateral", func([]json.RawMessage) (interface{}, error) { return nil, errors.New("reverted") })
	node.Handle("cfx_sendRawTransaction", func(params []json.RawMessage) (interface{}, error) {
		var raw hexutil.Bytes
		if err := json.Unmarshal(params[0], &raw); err != nil {
			return nil, err
		}
		tx := types.SignedTransaction{}
		if err := tx.Decode(raw, 1); err != nil {
			return nil, err
		}
		*nonces = append(*nonces, tx.UnsignedTransaction.Nonce.ToInt().Uint64())
		return "0x1111111111111111111111111111111111111111111111111111111111111111", nil
	})
	return node, nonces
}

// None of transactions is changed or sent if failed to estimate any of them, and they can be populated again after corrected.
func TestBulkSenderFailsToEstimate(t *testing.T) {
	node, nonces := newNodeRecordingNonces(t)
	client := sdk.MustNewClient(node.URL)
	client.SetAccountManager(sdk.NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1))

	to := cfxaddress.MustNewFromHex(contractAddress.GetHexAddress())
	sender := bulk.NewBulkSender(*client)
	var txs, originals []*types.UnsignedTransaction
	for i := 0; i < 4; i++ {
		tx := &types.UnsignedTransaction{To: &to}
		tx.StorageLimit = types.NewUint64(0)
		if i%2 == 0 {
			tx.Gas = types.NewBigInt(21000)
		}
		original := *tx
		txs, originals = append(txs, tx), append(originals, &original)
		sender.AppendTransaction(tx)
	}
	check := func(err error) {
		estimateErrs, ok := err.(*bulk.ErrBulkEstimate)
		assert.True(t, ok)
		assert.Len(t, *estimateErrs, 2)
		assert.ErrorContains(t, (*estimateErrs)[1], "reverted")
		assert.ErrorContains(t, (*estimateErrs)[3], "reverted")
		assert.Equal(t, originals, txs)
		assert.False(t, sender.IsPopulated())
		assert.Empty(t, *nonces)
	}

	populated, err := sender.PopulateTransactions(types.NONCE_TYPE_PENDING_NONCE)
	assert.Nil(t, populated)
	check(err)
	_, _, err = sender.SignAndSend()
	check(err)

	// the queue is not frozen, and the nonce source specified by user is still used
	txs[1].Gas, txs[3].Gas = types.NewBigInt(21000), types.NewBigInt(21000)
	txs[3].Nonce = types.NewBigInt(10)
	appended := &types.UnsignedTransaction{To: &to}
	appended.Gas, appended.StorageLimit = types.NewBigInt(21000), types.NewUint64(0)
	node.Handle("cfx_getAccountPendingTransactions", func([]json.RawMessage) (interface{}, error) { return nil, errors.New("not PENDING_NONCE") })
	_, txErrs, err := sender.AppendTransaction(appended).SignAndSend()
	assert.NoError(t, err)
	assert.Equal(t, make([]error, 5), txErrs)
	assert.Equal(t, []uint64{9, 11, 12, 10, 13}, *nonces)
	assert.True(t, sender.IsPopulated())
}

// The queue, senders and nonces can't be changed after populated.
func TestBulkSenderIsFrozenAfterPopulated(t *testing.T) {
	node, nonces := newNodeRecordingNonces(t)
	client := sdk.MustNewClient(node.URL)
	am := sdk.NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101",
		"0x0202020202020202020202020202020202020202020202020202020202020202"}, 1)
	client.SetAccountManager(am)
	account, another := am.List()[0], am.List()[1]
	withoutNetwork := cfxaddress.MustNewFromHex(account.GetHexAddress())

	newTx := func() *types.UnsignedTransaction {
		tx := &types.UnsignedTransaction{To: &contractAddress}
		tx.From, tx.Gas, tx.StorageLimit = &account, types.NewBigInt(21000), types.NewUint64(0)
		return tx
	}
	const frozen = "call Clear and append the transactions again"
	for name, c := range map[string]struct {
		change func(sender *bulk.BulkSender, txs []*types.UnsignedTransaction)
		errs   []string
	}{
		"nothing": {func(*bulk.BulkSender, []*types.UnsignedTransaction) {}, nil},
		"append": {func(sender *bulk.BulkSender, txs []*types.UnsignedTransaction) {
			sender.AppendTransaction(newTx())
		}, []string{"1 transactions are appended", frozen}},
		"append with all fields": {func(sender *bulk.BulkSender, txs []*types.UnsignedTransaction) {
			tx := *txs[2]
			tx.Nonce = types.NewBigInt(10)
			sender.AppendTransaction(&tx)
		}, []string{"1 transactions are appended", frozen}},
		"reorder": {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) {
			txs[1], txs[2] = txs[2], txs[1]
		}, []string{"the 1th transaction is replaced", frozen}},
		"sender":          {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { txs[1].From = &another }, []string{"the sender of the 1th", frozen}},
		"sender in place": {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { *txs[1].From = another }, []string{"the sender of the 1th", frozen}},
		"no sender":       {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { txs[1].From = nil }, []string{"the sender of the 1th", frozen}},
		"same sender":     {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { txs[1].From = &withoutNetwork }, nil},
		"generated nonce": {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { txs[2].Nonce = types.NewBigInt(20) }, []string{"the nonce of the 2th", frozen}},
		"nonce in place":  {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { txs[2].Nonce.ToInt().SetUint64(20) }, []string{"the nonce of the 2th", frozen}},
		"specified nonce": {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { txs[1].Nonce = types.NewBigInt(20) }, []string{"the nonce of the 1th", frozen}},
		"no nonce":        {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { txs[2].Nonce = nil }, []string{"the nonce of the 2th", frozen}},
		"same nonce":      {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { txs[2].Nonce = types.NewBigInt(9) }, nil},
		// other fields can be changed but not removed
		"gas":             {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { txs[1].Gas = types.NewBigInt(30000) }, nil},
		"no gas":          {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { txs[1].Gas = nil }, []string{"1th transaction: missing gas"}},
		"no storageLimit": {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { txs[1].StorageLimit = nil }, []string{"missing storageLimit"}},
		"no epochHeight":  {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { txs[1].EpochHeight = nil }, []string{"missing epochHeight"}},
		"no value":        {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { txs[1].Value = nil }, []string{"missing value"}},
		"no gasPrice":     {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) { txs[1].GasPrice = nil }, []string{"missing gasPrice"}},
		"no type": {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) {
			txs[1].GasPrice, txs[1].MaxFeePerGas, txs[1].MaxPriorityFeePerGas = nil, types.NewBigInt(2), types.NewBigInt(1)
		}, []string{"missing type"}},
		"no maxFeePerGas": {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) {
			txs[1].Type, txs[1].GasPrice, txs[1].MaxPriorityFeePerGas = types.TRANSACTION_TYPE_1559.Ptr(), nil, types.NewBigInt(1)
		}, []string{"missing maxFeePerGas"}},
		"no maxPriorityFeePerGas": {func(_ *bulk.BulkSender, txs []*types.UnsignedTransaction) {
			txs[1].Type, txs[1].GasPrice, txs[1].MaxFeePerGas = types.TRANSACTION_TYPE_1559.Ptr(), nil, types.NewBigInt(1)
		}, []string{"missing maxPriorityFeePerGas"}},
	} {
		*nonces = nil
		sender := bulk.NewBulkSender(*client)
		for i := 0; i < 3; i++ {
			from := account
			tx := newTx()
			tx.From = &from
			if i == 1 {
				tx.Nonce = types.NewBigInt(8)
			}
			sender.AppendTransaction(tx)
		}
		txs, err := sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
		assert.NoError(t, err, name)

		c.change(sender, txs)
		assert.True(t, sender.IsPopulated(), name)
		_, err = sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
		assert.ErrorContains(t, err, "already populated", name)

		_, txErrs, err := sender.SignAndSend()
		if len(c.errs) == 0 {
			assert.NoError(t, err, name)
			assert.Equal(t, make([]error, 3), txErrs, name)
			assert.Equal(t, []uint64{7, 8, 9}, *nonces, name)
			continue
		}
		for _, expect := range c.errs {
			assert.ErrorContains(t, err, expect, name)
		}
		assert.Empty(t, *nonces, name)
	}

	// a new queue is started by Clear, the transactions keep the populated nonces
	sender := bulk.NewBulkSender(*client).AppendTransaction(newTx()).AppendTransaction(newTx())
	txs, err := sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
	assert.NoError(t, err)
	sender.Clear()
	assert.False(t, sender.IsPopulated())
	sender.AppendTransaction(newTx())
	for _, tx := range txs {
		sender.AppendTransaction(tx)
	}
	*nonces = nil
	node.Return("txpool_nextNonce", "0x7")
	_, _, err = sender.SignAndSend()
	assert.NoError(t, err)
	assert.Equal(t, []uint64{9, 7, 8}, *nonces)

	// the same transactions are sent if it's called again, for example the network is broken
	*nonces = nil
	_, _, err = sender.SignAndSend()
	assert.NoError(t, err)
	assert.Equal(t, []uint64{9, 7, 8}, *nonces)
}

// The nonce can't be selected automatically if the status of pending transactions is unknown.
func TestBulkSenderFailsToGetPendingStatus(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	node.Return("cfx_getNextNonce", "0x7")
	node.Return("txpool_nextNonce", "0x9")
	client := sdk.MustNewClient(node.URL)
	am := sdk.NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1)
	client.SetAccountManager(am)
	account := am.List()[0]

	populate := func(nonce *hexutil.Big) (*types.UnsignedTransaction, error) {
		tx := &types.UnsignedTransaction{To: &contractAddress}
		tx.Nonce, tx.Gas, tx.StorageLimit = nonce, types.NewBigInt(21000), types.NewUint64(0)
		_, err := bulk.NewBulkSender(*client).AppendTransaction(tx).PopulateTransactions(types.NONCE_TYPE_AUTO)
		return tx, err
	}
	setStatus := func(status interface{}) {
		node.Return("cfx_getAccountPendingTransactions", map[string]interface{}{"pendingTransactions": []string{}, "firstTxStatus": status, "pendingCount": "0x1"})
	}

	for _, c := range []struct {
		status  interface{}
		expect  uint64
		pending bool
	}{{map[string]string{"pending": "notEnoughCash"}, 7, true}, {"ready", 9, false}, {nil, 9, false}} {
		setStatus(c.status)
		tx, err := populate(nil)
		assert.NoError(t, err)
		assert.Equal(t, c.expect, tx.Nonce.ToInt().Uint64())
		pending, err := bulk.CheckIfUser1stTxIsPending(bulk.NewBulkCaller(client), []types.Address{account})
		assert.NoError(t, err)
		assert.Equal(t, c.pending, pending[account.String()])
	}

	check := func(expectErr string) {
		tx, err := populate(nil)
		assert.ErrorContains(t, err, expectErr)
		assert.Nil(t, tx.Nonce)
		_, err = bulk.CheckIfUser1stTxIsPending(bulk.NewBulkCaller(client), []types.Address{account})
		assert.ErrorContains(t, err, expectErr)

		// the status is not required if the nonce is specified by user
		_, err = populate(types.NewBigInt(1))
		assert.NoError(t, err)
	}
	setStatus(map[string]string{"unknown": "reason"})
	check("unknown transaction status")
	node.Handle("cfx_getAccountPendingTransactions", func([]json.RawMessage) (interface{}, error) { return nil, errors.New("node is busy") })
	check("node is busy")
}

func TestBulkSenderPopulatesFeesByType(t *testing.T) {
	requests := make(map[string]int)
	newNode := func(block map[string]string) *mockrpc.Node {
		node := mockrpc.New(t, 1, 1)
		for method, result := range map[string]interface{}{"cfx_getNextNonce": "0x7", "txpool_nextNonce": "0x7", "cfx_gasPrice": "0x5",
			"cfx_maxPriorityFeePerGas": "0x3", "cfx_getBlockByEpochNumber": block,
			"cfx_sendRawTransaction": "0x1111111111111111111111111111111111111111111111111111111111111111"} {
			method, result := method, result
			node.Handle(method, func([]json.RawMessage) (interface{}, error) {
				requests[method]++
				return result, nil
			})
		}
		return node
	}
	newSender := func(node *mockrpc.Node) *bulk.BulkSender {
		client := sdk.MustNewClient(node.URL)
		client.SetAccountManager(sdk.NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1))
		return bulk.NewBulkSender(*client)
	}
	fee := func(value uint64) *hexutil.Big {
		if value == 0 {
			return nil
		}
		return types.NewBigInt(value)
	}
	newTx := func(txType *types.TransactionType, gasPrice, maxFee, priorityFee uint64) *types.UnsignedTransaction {
		tx := &types.UnsignedTransaction{To: &contractAddress}
		tx.Gas, tx.StorageLimit, tx.Type = types.NewBigInt(21000), types.NewUint64(0), txType
		tx.GasPrice, tx.MaxFeePerGas, tx.MaxPriorityFeePerGas = fee(gasPrice), fee(maxFee), fee(priorityFee)
		return tx
	}
	legacy, dynamic := types.TRANSACTION_TYPE_LEGACY.Ptr(), types.TRANSACTION_TYPE_1559.Ptr()
	node := newNode(map[string]string{"baseFeePerGas": "0xa"})

	for _, c := range []struct{ tx, expect *types.UnsignedTransaction }{
		{newTx(nil, 0, 0, 0), newTx(nil, 5, 0, 0)},
		{newTx(legacy, 0, 0, 0), newTx(legacy, 5, 0, 0)},
		{newTx(dynamic, 0, 0, 0), newTx(dynamic, 0, 23, 3)},
		{newTx(dynamic, 0, 9, 0), newTx(dynamic, 0, 9, 3)},
		{newTx(dynamic, 0, 0, 4), newTx(dynamic, 0, 24, 4)},
		{newTx(dynamic, 0, 0, 25), newTx(dynamic, 0, 45, 25)},
		{newTx(dynamic, 0, 9, 4), newTx(dynamic, 0, 9, 4)},
		{newTx(dynamic, 6, 0, 0), newTx(dynamic, 0, 6, 6)},
		{newTx(nil, 0, 9, 4), newTx(dynamic, 0, 9, 4)},
	} {
		sender := newSender(node).AppendTransaction(c.tx)
		_, err := sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
		assert.NoError(t, err)
		assert.True(t, sender.IsPopulated())
		assert.Equal(t, c.expect.Type, c.tx.Type)
		assert.Equal(t, []*hexutil.Big{c.expect.GasPrice, c.expect.MaxFeePerGas, c.expect.MaxPriorityFeePerGas},
			[]*hexutil.Big{c.tx.GasPrice, c.tx.MaxFeePerGas, c.tx.MaxPriorityFeePerGas})
	}

	// only the missing fees are requested, and the values are not shared by transactions
	for _, c := range []struct {
		maxFee, priorityFee uint64
		method              string
	}{{0, 4, "cfx_maxPriorityFeePerGas"}, {9, 0, "cfx_getBlockByEpochNumber"}} {
		requests = make(map[string]int)
		_, err := newSender(node).AppendTransaction(newTx(dynamic, 0, c.maxFee, c.priorityFee)).PopulateTransactions(types.NONCE_TYPE_NONCE)
		assert.NoError(t, err)
		assert.Zero(t, requests[c.method])
	}
	txs := []*types.UnsignedTransaction{newTx(dynamic, 0, 0, 0), newTx(dynamic, 0, 0, 0), newTx(dynamic, 6, 0, 0), newTx(nil, 0, 0, 0), newTx(nil, 0, 0, 0)}
	independent := newSender(node)
	for _, tx := range txs {
		independent.AppendTransaction(tx)
	}
	_, err := independent.PopulateTransactions(types.NONCE_TYPE_NONCE)
	assert.NoError(t, err)
	txs[0].MaxPriorityFeePerGas.ToInt().SetUint64(1)
	txs[2].MaxPriorityFeePerGas.ToInt().SetUint64(1)
	txs[3].GasPrice.ToInt().SetUint64(1)
	*txs[3].EpochHeight = 1
	assert.Equal(t, types.NewBigInt(3), txs[1].MaxPriorityFeePerGas)
	assert.Equal(t, types.NewBigInt(6), txs[2].MaxFeePerGas)
	assert.Equal(t, types.NewBigInt(5), txs[4].GasPrice)
	assert.Equal(t, types.NewUint64(100), txs[4].EpochHeight)

	// the gas is estimated with the populated fees
	var estimated types.CallRequest
	node.Handle("cfx_estimateGasAndCollateral", func(params []json.RawMessage) (interface{}, error) {
		estimated = types.CallRequest{}
		return map[string]string{"gasLimit": "0x5208", "gasUsed": "0x5208", "storageCollateralized": "0x0"}, json.Unmarshal(params[0], &estimated)
	})
	for _, tx := range []*types.UnsignedTransaction{newTx(dynamic, 0, 0, 25), newTx(dynamic, 0, 9, 4)} {
		tx.Gas = nil
		_, err := newSender(node).AppendTransaction(tx).PopulateTransactions(types.NONCE_TYPE_NONCE)
		assert.NoError(t, err)
		assert.Equal(t, types.NewUint64(2), estimated.TransactionType)
		assert.Equal(t, tx.MaxFeePerGas, estimated.MaxFeePerGas)
		assert.Equal(t, tx.MaxPriorityFeePerGas, estimated.MaxPriorityFeePerGas)
	}

	// the fees can be changed after populated, and nothing is requested again
	sender := newSender(node).AppendTransaction(newTx(nil, 0, 0, 0)).AppendTransaction(newTx(dynamic, 0, 0, 0))
	changed, err := sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
	assert.NoError(t, err)
	changed[0].GasPrice, changed[1].MaxFeePerGas = types.NewBigInt(6), types.NewBigInt(30)
	requests = make(map[string]int)
	_, txErrs, err := sender.SignAndSend()
	assert.NoError(t, err)
	assert.Equal(t, []error{nil, nil}, txErrs)
	assert.Equal(t, map[string]int{"cfx_sendRawTransaction": 2}, requests)

	// nothing is sent or changed if the fees can't be populated
	nullFeeNode, nullBlockNode := newNode(map[string]string{"baseFeePerGas": "0xa"}), newNode(nil)
	nullFeeNode.Return("cfx_maxPriorityFeePerGas", nil)
	for _, c := range []struct {
		node *mockrpc.Node
		tx   *types.UnsignedTransaction
		err  string
	}{
		{node, newTx(dynamic, 0, 2, 0), "maxFeePerGas (0x2) < maxPriorityFeePerGas (0x3)"},
		{newNode(map[string]string{}), newTx(dynamic, 0, 0, 0), "not supported"},
		{nullBlockNode, newTx(dynamic, 0, 0, 0), "not supported"},
		{nullFeeNode, newTx(dynamic, 0, 0, 0), "null"},
	} {
		original := *c.tx
		requests = make(map[string]int)
		_, _, err := newSender(c.node).AppendTransaction(c.tx).SignAndSend()
		assert.ErrorContains(t, err, c.err)
		assert.Equal(t, original, *c.tx)
		assert.Zero(t, requests["cfx_sendRawTransaction"])
	}

	// the conflicted fees are rejected when populating, and when signing if they are set after populated
	for _, c := range []struct {
		fees *types.UnsignedTransaction
		err  string
	}{
		{newTx(dynamic, 0, 4, 9), "maxFeePerGas (0x4) < maxPriorityFeePerGas (0x9)"},
		{newTx(nil, 5, 9, 0), "both gasPrice"},
		{newTx(dynamic, 5, 9, 4), "both gasPrice"},
		{newTx(dynamic, 5, 0, 4), "both gasPrice"},
		{newTx(legacy, 0, 9, 4), "type"},
	} {
		requests = make(map[string]int)
		original := *c.fees
		_, err := newSender(node).AppendTransaction(newTx(nil, 0, 0, 0)).AppendTransaction(c.fees).PopulateTransactions(types.NONCE_TYPE_NONCE)
		assert.ErrorContains(t, err, "1th transaction")
		assert.ErrorContains(t, err, c.err)
		assert.Equal(t, original, *c.fees)

		tx := newTx(nil, 0, 0, 0)
		sender := newSender(node).AppendTransaction(newTx(nil, 0, 0, 0)).AppendTransaction(tx)
		_, err = sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
		assert.NoError(t, err)
		tx.Type, tx.GasPrice, tx.MaxFeePerGas, tx.MaxPriorityFeePerGas = original.Type, original.GasPrice, original.MaxFeePerGas, original.MaxPriorityFeePerGas
		_, _, err = sender.SignAndSend()
		assert.ErrorContains(t, err, "1th transaction")
		assert.ErrorContains(t, err, c.err)
		assert.Zero(t, requests["cfx_sendRawTransaction"])
	}
}

func TestBulkSenderSignsCompletedTransactions(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	node.Return("cfx_getNextNonce", "0x7")
	node.Return("txpool_nextNonce", "0x7")
	var chainIDs []*hexutil.Uint
	node.Handle("cfx_sendRawTransaction", func(params []json.RawMessage) (interface{}, error) {
		var raw hexutil.Bytes
		if err := json.Unmarshal(params[0], &raw); err != nil {
			return nil, err
		}
		tx := types.SignedTransaction{}
		if err := tx.Decode(raw, 1); err != nil {
			return nil, err
		}
		chainIDs = append(chainIDs, tx.UnsignedTransaction.ChainID)
		return "0x1111111111111111111111111111111111111111111111111111111111111111", nil
	})

	key := "0x0101010101010101010101010101010101010101010101010101010101010101"
	account := sdk.NewPrivatekeyAccountManager([]string{key}, 1).List()[0]
	withoutNetwork := cfxaddress.MustNewFromHex(account.GetHexAddress())
	original := withoutNetwork

	// the network of from address and the chain ID are removed after populated
	signAndSend := func(managerNetworkID uint32, chainID *hexutil.Uint) error {
		chainIDs = nil
		client := sdk.MustNewClient(node.URL)
		client.SetAccountManager(sdk.NewPrivatekeyAccountManager([]string{key}, managerNetworkID))
		tx := &types.UnsignedTransaction{To: &contractAddress}
		tx.From, tx.Gas, tx.StorageLimit = &account, types.NewBigInt(21000), types.NewUint64(0)
		sender := bulk.NewBulkSender(*client).AppendTransaction(tx)
		_, err := sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
		assert.NoError(t, err)

		tx.From, tx.ChainID = &withoutNetwork, chainID
		_, txErrs, err := sender.SignAndSend()
		for _, txErr := range txErrs {
			assert.NoError(t, txErr)
		}
		assert.Equal(t, original, withoutNetwork)
		return err
	}

	for _, chainID := range []*hexutil.Uint{nil, types.NewUint(1)} {
		assert.NoError(t, signAndSend(1, chainID))
		assert.Equal(t, []*hexutil.Uint{types.NewUint(1)}, chainIDs)

		// the account manager belongs to another network
		assert.ErrorContains(t, signAndSend(1029, chainID), "from address")
		assert.Empty(t, chainIDs)
	}
}

func TestGeneratedBulkBindingsWhenPackFails(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	node.Return("cfx_call", "0x0000000000000000000000000000000000000000000000000000000000000005")
	client := sdk.MustNewClient(node.URL)
	value := types.NewBigInt(1000)
	owner := contractAddress.MustGetCommonAddress()

	transactor, err := standardcontract.NewERC20BulkTransactor(contractAddress, client)
	assert.NoError(t, err)

	_, err = transactor.TransferWithError(&bind.TransactOpts{Value: value}, owner, big.NewInt(-1))
	assert.Error(t, err)

	tx, err := transactor.TransferWithError(&bind.TransactOpts{Value: value}, owner, big.NewInt(1))
	assert.NoError(t, err)
	assert.Equal(t, transactor.Transfer(&bind.TransactOpts{Value: value}, owner, big.NewInt(1)), tx)
	assert.Len(t, tx.Data, 4+32*2)

	// the error of packing is kept after executing, and other requests are not affected
	erc721, err := standardcontract.NewERC721BulkCaller(contractAddress, client)
	assert.NoError(t, err)
	caller := bulk.NewBulkCaller(client)
	_, badErr := erc721.OwnerOf(*caller, nil, big.NewInt(-1))
	assert.Error(t, *badErr)
	balance, balanceErr := erc721.BalanceOf(*caller, nil, owner)
	assert.NoError(t, caller.Execute())
	assert.Error(t, *badErr)
	assert.NoError(t, *balanceErr)
	assert.Equal(t, big.NewInt(5), *balance)
}
