package sdk

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"testing"

	"github.com/Conflux-Chain/go-conflux-sdk/constants"
	"github.com/Conflux-Chain/go-conflux-sdk/internal/mockrpc"
	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/ethereum/go-ethereum/crypto"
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
