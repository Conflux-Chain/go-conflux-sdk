package internalcontract

import (
	"encoding/json"
	"math/big"
	"testing"

	sdk "github.com/Conflux-Chain/go-conflux-sdk"
	"github.com/Conflux-Chain/go-conflux-sdk/internal/mockrpc"
	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/stretchr/testify/assert"
)

// The contracts must use the client which they are created by, even if there are other clients of the same network.
func TestContractsUseTheirOwnClient(t *testing.T) {
	keys := []string{
		"0x0101010101010101010101010101010101010101010101010101010101010101",
		"0x0202020202020202020202020202020202020202020202020202020202020202",
	}
	for _, key := range keys {
		am, err := sdk.NewPrivatekeyAccountManagerWithError([]string{key}, 1)
		assert.NoError(t, err)

		var sender string
		sent := 0
		node := mockrpc.New(t, 1, 1)
		node.Handle("txpool_nextNonce", func(params []json.RawMessage) (interface{}, error) {
			assert.NoError(t, json.Unmarshal(params[0], &sender))
			return "0x7", nil
		})
		node.Handle("cfx_sendRawTransaction", func([]json.RawMessage) (interface{}, error) {
			sent++
			return "0x1111111111111111111111111111111111111111111111111111111111111111", nil
		})
		client := sdk.MustNewClient(node.URL)
		client.SetAccountManager(am)

		staking, err := NewStaking(client)
		assert.NoError(t, err)
		adminControl, err := NewAdminControl(client)
		assert.NoError(t, err)
		crossSpaceCall, err := NewCrossSpaceCall(client)
		assert.NoError(t, err)
		paramsControl, err := NewParamsControl(client)
		assert.NoError(t, err)
		posRegister, err := NewPoSRegister(client)
		assert.NoError(t, err)
		sponsor, err := NewSponsor(client)
		assert.NoError(t, err)
		for _, contract := range []sdk.Contract{staking.Contract, adminControl.Contract, crossSpaceCall.Contract,
			paramsControl.Contract, posRegister.Contract, sponsor.Contract} {
			assert.Same(t, client, contract.Client)
		}

		option := &types.ContractMethodSendOption{
			Gas:          types.NewBigInt(100000),
			StorageLimit: types.NewUint64(0),
			GasPrice:     types.NewBigInt(1),
		}
		_, err = staking.Deposit(option, big.NewInt(1))
		assert.NoError(t, err)
		assert.Equal(t, am.List()[0].String(), sender)
		assert.Equal(t, 1, sent)
	}
}
