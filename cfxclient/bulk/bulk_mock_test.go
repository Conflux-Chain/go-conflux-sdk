package bulk_test

import (
	"encoding/json"
	"errors"
	"math/big"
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
	for _, method := range []string{"cfx_getTransactionByHash", "cfx_getTransactionReceipt", "cfx_getBlockByHash"} {
		node.Handle(method, respond)
	}

	caller := bulk.NewBulkCaller(sdk.MustNewClient(node.URL))
	existTx, existErr := caller.GetTransactionByHash(exist)
	_, badErr := caller.GetTransactionByHash(bad)
	missingTx, missingErr := caller.GetTransactionByHash(missing)
	receipt, receiptErr := caller.GetTransactionReceipt(missing)
	summary, summaryErr := caller.GetBlockSummaryByHash(missing)
	block, blockErr := caller.GetBlockByHash(missing)

	assert.NoError(t, caller.Execute())
	assert.NoError(t, *existErr)
	assert.Equal(t, exist, existTx.Hash)
	assert.ErrorContains(t, *badErr, "node is busy")
	for _, err := range []*error{missingErr, receiptErr, summaryErr, blockErr} {
		assert.NoError(t, *err)
	}
	assert.Equal(t, &types.Transaction{}, missingTx)
	assert.Equal(t, &types.TransactionReceipt{}, receipt)
	assert.Equal(t, &types.BlockSummary{}, summary)
	assert.Equal(t, &types.Block{}, block)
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

// The transactions may be changed or appended after populated.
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
		for _, isAppend := range []bool{false, true} {
			sent = 0
			sender := bulk.NewBulkSender(*client)
			for i := 0; i < 2; i++ {
				to := contractAddress
				tx := &types.UnsignedTransaction{To: &to}
				tx.Gas, tx.StorageLimit = types.NewBigInt(21000), types.NewUint64(0)
				if i == 0 || !isAppend {
					sender.AppendTransaction(tx)
				}
			}
			txs, err := sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
			assert.NoError(t, err)
			if isAppend {
				appended := *txs[0]
				tc.update(&appended)
				sender.AppendTransaction(&appended)
			} else {
				tc.update(txs[1])
			}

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

// The transactions failed to estimate are not changed, and the others are populated.
func TestBulkSenderKeepsTransactionsFailedToEstimate(t *testing.T) {
	key := "0x0101010101010101010101010101010101010101010101010101010101010101"
	node := mockrpc.New(t, 1, 1)
	node.Return("cfx_getNextNonce", "0x7")
	node.Return("txpool_nextNonce", "0x7")
	node.Handle("cfx_estimateGasAndCollateral", func([]json.RawMessage) (interface{}, error) { return nil, errors.New("reverted") })
	var senders []string
	var nonces []uint64
	node.Handle("cfx_sendRawTransaction", func(params []json.RawMessage) (interface{}, error) {
		var raw hexutil.Bytes
		if err := json.Unmarshal(params[0], &raw); err != nil {
			return nil, err
		}
		tx := types.SignedTransaction{}
		if err := tx.Decode(raw, 1); err != nil {
			return nil, err
		}
		sender, err := tx.Sender(1)
		senders, nonces = append(senders, sender.String()), append(nonces, tx.UnsignedTransaction.Nonce.ToInt().Uint64())
		return "0x1111111111111111111111111111111111111111111111111111111111111111", err
	})
	client := sdk.MustNewClient(node.URL)
	am := sdk.NewPrivatekeyAccountManager([]string{key}, 1)
	client.SetAccountManager(am)

	to := cfxaddress.MustNewFromHex(contractAddress.GetHexAddress())
	failed, good := &types.UnsignedTransaction{To: &to}, &types.UnsignedTransaction{To: &to}
	good.Gas, good.StorageLimit = types.NewBigInt(21000), types.NewUint64(0)
	original := *failed

	sender := bulk.NewBulkSender(*client).AppendTransaction(failed).AppendTransaction(good)
	_, err := sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
	estimateErrs, ok := err.(*bulk.ErrBulkEstimate)
	assert.True(t, ok)
	assert.Len(t, *estimateErrs, 1)
	assert.Equal(t, original, *failed)
	assert.Equal(t, uint64(7), good.Nonce.ToInt().Uint64())
	assert.Equal(t, uint(1), uint(*good.ChainID))

	// nothing is sent if the error is ignored, otherwise the failed one is signed with nonce 0
	assert.False(t, sender.IsPopulated())
	_, _, err = sender.SignAndSend()
	assert.ErrorContains(t, err, "reverted")
	assert.Empty(t, senders)
	assert.Equal(t, original, *failed)

	// the missing fields are populated after it's fixed by user, and so are the ones of appended transaction
	failed.Gas, failed.StorageLimit = types.NewBigInt(21000), types.NewUint64(0)
	appended := &types.UnsignedTransaction{To: &to}
	appended.Gas, appended.StorageLimit = types.NewBigInt(21000), types.NewUint64(0)
	for i, tx := range []*types.UnsignedTransaction{nil, appended} {
		if tx != nil {
			assert.True(t, sender.IsPopulated())
			sender.AppendTransaction(tx)
		}
		senders, nonces = nil, nil
		assert.False(t, sender.IsPopulated())
		_, txErrs, err := sender.SignAndSend()
		assert.NoError(t, err)
		assert.Equal(t, make([]error, i+2), txErrs)
		for _, sender := range senders {
			assert.Equal(t, am.List()[0].String(), sender)
		}
		// the nonces used by populated transactions are not reused
		assert.Equal(t, []uint64{7, 8, 9}[:i+2], nonces)
	}
}

// The transactions of a sender are executed in the order of queue even if some of them are populated later.
func TestBulkSenderKeepsOrderWhenPopulatedAgain(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	node.Return("cfx_getNextNonce", "0x7")
	node.Return("txpool_nextNonce", "0x7")
	node.Return("cfx_sendRawTransaction", "0x1111111111111111111111111111111111111111111111111111111111111111")
	node.Handle("cfx_estimateGasAndCollateral", func([]json.RawMessage) (interface{}, error) { return nil, errors.New("reverted") })
	client := sdk.MustNewClient(node.URL)
	client.SetAccountManager(sdk.NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1))

	newTx := func() *types.UnsignedTransaction {
		tx := &types.UnsignedTransaction{To: &contractAddress}
		tx.Gas, tx.StorageLimit = types.NewBigInt(21000), types.NewUint64(0)
		return tx
	}
	// the nonces of before and after are generated, and the others are changed by user after generated
	before, failed, after, replaced, modified, appended := newTx(), newTx(), newTx(), newTx(), newTx(), newTx()
	failed.Gas = nil
	sender := bulk.NewBulkSender(*client)
	txs := []*types.UnsignedTransaction{before, failed, after, replaced, modified}
	for _, tx := range txs {
		sender.AppendTransaction(tx)
	}
	checkNonces := func(expect ...uint64) {
		var actual []uint64
		for _, tx := range txs {
			if tx.Nonce == nil {
				actual = append(actual, 0)
			} else {
				actual = append(actual, tx.Nonce.ToInt().Uint64())
			}
		}
		assert.Equal(t, expect, actual)
	}

	_, err := sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
	assert.Error(t, err)
	checkNonces(7, 0, 8, 9, 10)
	replaced.Nonce = types.NewBigInt(9)
	modified.Nonce.ToInt().SetUint64(20)

	// failed again
	_, _, err = sender.SignAndSend()
	assert.Error(t, err)
	checkNonces(7, 0, 8, 9, 20)

	// another one failed, its nonce is generated again too
	failed.Gas, after.Gas = types.NewBigInt(21000), nil
	_, err = sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
	assert.Error(t, err)
	checkNonces(7, 8, 0, 9, 20)

	after.Gas = types.NewBigInt(21000)
	_, _, err = sender.SignAndSend()
	assert.NoError(t, err)
	checkNonces(7, 8, 10, 9, 20)

	// the nonces are never changed after sent, otherwise the transactions are executed twice
	before.Nonce = nil
	txs = append(txs, appended)
	_, _, err = sender.AppendTransaction(appended).SignAndSend()
	assert.NoError(t, err)
	checkNonces(7, 8, 10, 9, 20, 11)
}

func TestBulkSenderGeneratesNoncesAgain(t *testing.T) {
	account := sdk.NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1)
	for name, c := range map[string]struct {
		first, second string  // the next nonces of node
		explicit      *uint64 // the nonce set to the failed transaction by user
		full          bool    // all fields of the failed transaction are set by user
		reset         bool    // the generated nonces are set to nil by user
		expect        []uint64
		err           string
	}{
		"same":                       {first: "0x7", second: "0x7", expect: []uint64{7, 8, 9}},
		"decreased":                  {first: "0x9", second: "0x7", expect: []uint64{7, 8, 9}},
		"first is used":              {first: "0x7", second: "0x8", err: "nonce 7 generated for the 0th transaction is already used"},
		"all are used":               {first: "0x7", second: "0x9", err: "nonce 7 generated for the 0th transaction is already used"},
		"first is reset":             {first: "0x7", second: "0x8", reset: true, expect: []uint64{8, 9, 10}},
		"conflict":                   {first: "0x7", second: "0x7", explicit: newUint64(8), expect: []uint64{7, 8, 9}},
		"conflict with the first":    {first: "0x7", second: "0x7", explicit: newUint64(7), expect: []uint64{8, 7, 9}},
		"conflict with all fields":   {first: "0x7", second: "0x7", explicit: newUint64(8), full: true, expect: []uint64{7, 8, 9}},
		"no conflict":                {first: "0x7", second: "0x5", explicit: newUint64(20), full: true, expect: []uint64{7, 20, 8}},
		"conflict with the used one": {first: "0x7", second: "0x9", explicit: newUint64(8), full: true, err: "already used"},
	} {
		node := mockrpc.New(t, 1, 1)
		var nonces []uint64
		node.Handle("cfx_sendRawTransaction", func(params []json.RawMessage) (interface{}, error) {
			var raw hexutil.Bytes
			if err := json.Unmarshal(params[0], &raw); err != nil {
				return nil, err
			}
			tx := types.SignedTransaction{}
			err := tx.Decode(raw, 1)
			nonces = append(nonces, tx.UnsignedTransaction.Nonce.ToInt().Uint64())
			return "0x1111111111111111111111111111111111111111111111111111111111111111", err
		})
		node.Handle("cfx_estimateGasAndCollateral", func([]json.RawMessage) (interface{}, error) { return nil, errors.New("reverted") })
		setNextNonce := func(nonce string) {
			node.Return("cfx_getNextNonce", nonce)
			node.Return("txpool_nextNonce", nonce)
		}
		client := sdk.MustNewClient(node.URL)
		client.SetAccountManager(account)

		sender := bulk.NewBulkSender(*client)
		txs := make([]*types.UnsignedTransaction, 3)
		for i := range txs {
			txs[i] = &types.UnsignedTransaction{To: &contractAddress}
			txs[i].Gas, txs[i].StorageLimit = types.NewBigInt(21000), types.NewUint64(0)
			sender.AppendTransaction(txs[i])
		}
		failed := txs[1]
		failed.Gas = nil

		setNextNonce(c.first)
		_, err := sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
		assert.Error(t, err, name)
		setNextNonce(c.second)

		failed.Gas = types.NewBigInt(21000)
		if c.explicit != nil {
			failed.Nonce = types.NewBigInt(*c.explicit)
		}
		if c.reset {
			txs[0].Nonce, txs[2].Nonce = nil, nil
		}
		if c.full {
			failed.From, failed.ChainID, failed.GasPrice = &account.List()[0], types.NewUint(1), types.NewBigInt(1)
			failed.Value, failed.EpochHeight = types.NewBigInt(0), types.NewUint64(1)
		}
		_, _, err = sender.SignAndSend()
		if c.err != "" {
			assert.ErrorContains(t, err, c.err, name)
		} else {
			assert.NoError(t, err, name)
		}
		assert.Equal(t, c.expect, nonces, name)
	}
}

// The nonce generated for the original sender can't be used by the new one, and the following transactions are blocked if a
// nonce is not used any more.
func TestBulkSenderGeneratesNoncesAgainWhenChanged(t *testing.T) {
	am := sdk.NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101",
		"0x0202020202020202020202020202020202020202020202020202020202020202"}, 1)
	a, b := am.List()[0], am.List()[1]

	node := mockrpc.New(t, 1, 1)
	nonces := map[string]string{a.String(): "0xa", b.String(): "0x2"}
	for _, method := range []string{"cfx_getNextNonce", "txpool_nextNonce"} {
		node.Handle(method, func(params []json.RawMessage) (interface{}, error) {
			var address string
			err := json.Unmarshal(params[0], &address)
			return nonces[address], err
		})
	}
	sent := make(map[string][]uint64)
	node.Handle("cfx_sendRawTransaction", func(params []json.RawMessage) (interface{}, error) {
		var raw hexutil.Bytes
		if err := json.Unmarshal(params[0], &raw); err != nil {
			return nil, err
		}
		tx := types.SignedTransaction{}
		if err := tx.Decode(raw, 1); err != nil {
			return nil, err
		}
		sender, err := tx.Sender(1)
		sent[sender.String()] = append(sent[sender.String()], tx.UnsignedTransaction.Nonce.ToInt().Uint64())
		return "0x1111111111111111111111111111111111111111111111111111111111111111", err
	})
	client := sdk.MustNewClient(node.URL)
	client.SetAccountManager(am)

	cases := map[string]struct {
		first   *hexutil.Big // not nil if the nonce of the first transaction is specified as 10 by user
		change  func(txs []*types.UnsignedTransaction)
		expectA []uint64
		expectB []uint64
	}{
		"sender":                      {nil, func(txs []*types.UnsignedTransaction) { txs[1].From = &b }, []uint64{10, 11}, []uint64{2, 3}},
		"all senders":                 {nil, func(txs []*types.UnsignedTransaction) { txs[0].From, txs[1].From, txs[2].From = &b, &b, &b }, nil, []uint64{2, 3, 4, 5}},
		"sender and nonce":            {nil, func(txs []*types.UnsignedTransaction) { txs[1].From, txs[1].Nonce = &b, types.NewBigInt(9) }, []uint64{10, 11}, []uint64{9, 2}},
		"nonce of the first":          {nil, func(txs []*types.UnsignedTransaction) { txs[0].Nonce = types.NewBigInt(13) }, []uint64{13, 10, 11}, []uint64{2}},
		"nonce in place":              {nil, func(txs []*types.UnsignedTransaction) { txs[1].Nonce.ToInt().SetUint64(13) }, []uint64{10, 13, 11}, []uint64{2}},
		"nonce of the same":           {nil, func(txs []*types.UnsignedTransaction) { txs[1].Nonce = types.NewBigInt(11) }, []uint64{10, 11, 12}, []uint64{2}},
		"specified nonce":             {types.NewBigInt(10), func(txs []*types.UnsignedTransaction) { txs[0].Nonce = types.NewBigInt(13) }, []uint64{13, 10, 11}, []uint64{2}},
		"specified nonce in place":    {types.NewBigInt(10), func(txs []*types.UnsignedTransaction) { txs[0].Nonce.ToInt().SetUint64(13) }, []uint64{13, 10, 11}, []uint64{2}},
		"sender of specified nonce":   {types.NewBigInt(10), func(txs []*types.UnsignedTransaction) { txs[0].From = &b }, []uint64{10, 11}, []uint64{10, 2}},
		"specified nonce to generate": {types.NewBigInt(10), func(txs []*types.UnsignedTransaction) { txs[0].Nonce = nil }, []uint64{10, 11, 12}, []uint64{2}},
	}
	check := func(name string, populateAgain bool) {
		c := cases[name]
		sent = make(map[string][]uint64)
		sender := bulk.NewBulkSender(*client)
		var txs []*types.UnsignedTransaction
		for _, from := range []types.Address{a, a, a, b} {
			from := from
			tx := &types.UnsignedTransaction{To: &contractAddress}
			tx.From, tx.Gas, tx.StorageLimit = &from, types.NewBigInt(21000), types.NewUint64(0)
			txs = append(txs, tx)
			sender.AppendTransaction(tx)
		}
		if c.first != nil {
			txs[0].Nonce = types.NewBigInt(10)
		}
		_, err := sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
		assert.NoError(t, err)
		assert.True(t, sender.IsPopulated())

		c.change(txs)
		if populateAgain {
			_, err = sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
			assert.NoError(t, err, name)
			assert.True(t, sender.IsPopulated(), name)
		}
		_, _, err = sender.SignAndSend()
		assert.NoError(t, err, name)
		assert.True(t, sender.IsPopulated(), name)
		assert.Equal(t, c.expectA, sent[a.String()], name)
		assert.Equal(t, c.expectB, sent[b.String()], name)
	}
	for name := range cases {
		check(name, false)
		check(name, true)
	}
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

func newUint64(value uint64) *uint64 {
	return &value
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

	// the batch is not populated again by appending a transaction with all fields
	sender := newSender(node).AppendTransaction(newTx(nil, 0, 0, 0))
	_, err = sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
	assert.NoError(t, err)
	account := sdk.NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1).List()[0]
	full := newTx(dynamic, 0, 9, 4)
	full.From, full.Nonce, full.ChainID, full.Value, full.EpochHeight = &account, types.NewBigInt(8), types.NewUint(1), types.NewBigInt(0), types.NewUint64(1)
	sender.AppendTransaction(full)
	assert.True(t, sender.IsPopulated())
	requests = make(map[string]int)
	_, txErrs, err := sender.SignAndSend()
	assert.NoError(t, err)
	assert.Equal(t, []error{nil, nil}, txErrs)
	assert.Equal(t, map[string]int{"cfx_sendRawTransaction": 2}, requests)
	assert.Nil(t, full.GasPrice)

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

	// the appended transaction has no network of from address, and it's populated before signing if it has no chain ID
	signAndSend := func(managerNetworkID uint32, chainID *hexutil.Uint) error {
		chainIDs = nil
		client := sdk.MustNewClient(node.URL)
		client.SetAccountManager(sdk.NewPrivatekeyAccountManager([]string{key}, managerNetworkID))
		tx := &types.UnsignedTransaction{To: &contractAddress}
		tx.From, tx.Gas, tx.StorageLimit = &account, types.NewBigInt(21000), types.NewUint64(0)
		sender := bulk.NewBulkSender(*client).AppendTransaction(tx)
		_, err := sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
		assert.NoError(t, err)

		appended := *tx
		appended.From, appended.ChainID = &withoutNetwork, chainID
		sender.Clear()
		_, err = sender.PopulateTransactions(types.NONCE_TYPE_NONCE)
		assert.NoError(t, err)
		_, txErrs, err := sender.AppendTransaction(&appended).SignAndSend()
		for _, txErr := range txErrs {
			assert.NoError(t, txErr)
		}
		assert.Equal(t, types.NewUint(1), appended.ChainID)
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
