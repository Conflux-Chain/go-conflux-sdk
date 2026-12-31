package internalcontract

import (
	"bytes"
	"encoding/json"
	"math/big"
	"testing"

	sdk "github.com/Conflux-Chain/go-conflux-sdk"
	"github.com/Conflux-Chain/go-conflux-sdk/internal/mockrpc"
	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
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

// The arguments of contract methods don't contain the network, so it must be checked before.
func TestArgumentsOfOtherNetwork(t *testing.T) {
	const hash = "0x1111111111111111111111111111111111111111111111111111111111111111"
	sent, called := 0, 0
	node := mockrpc.New(t, 1, 1)
	node.Handle("cfx_sendRawTransaction", func([]json.RawMessage) (interface{}, error) {
		sent++
		return hash, nil
	})
	node.Handle("cfx_call", func([]json.RawMessage) (interface{}, error) {
		called++
		return hash, nil
	})
	node.Return("txpool_nextNonce", "0x7")
	client := sdk.MustNewClient(node.URL)
	client.SetAccountManager(sdk.NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1))

	const hex = "0x8000000000000000000000000000000000000001"
	testnet, unspecified := cfxaddress.MustNewFromHex(hex, 1), cfxaddress.MustNewFromHex(hex)
	mainnet := cfxaddress.MustNewFromHex(hex, 1029)

	staking, err := NewStaking(client)
	assert.NoError(t, err)
	admin, err := NewAdminControl(client)
	assert.NoError(t, err)
	cross, err := NewCrossSpaceCall(client)
	assert.NoError(t, err)
	params, err := NewParamsControl(client)
	assert.NoError(t, err)
	sponsor, err := NewSponsor(client)
	assert.NoError(t, err)

	option := &types.ContractMethodSendOption{Gas: types.NewBigInt(100000), StorageLimit: types.NewUint64(0), GasPrice: types.NewBigInt(1)}
	one := big.NewInt(1)
	type address = types.Address
	drop := func(_ interface{}, err error) error { return err }

	sends := map[string]func(a, b address) error{
		"Destroy":                 func(a, _ address) error { return drop(admin.Destroy(option, a)) },
		"SetAdmin":                func(a, b address) error { return drop(admin.SetAdmin(option, a, b)) },
		"AddPrivilegeByAdmin":     func(a, b address) error { return drop(sponsor.AddPrivilegeByAdmin(option, a, []address{a, b})) },
		"RemovePrivilegeByAdmin":  func(a, b address) error { return drop(sponsor.RemovePrivilegeByAdmin(option, a, []address{a, b})) },
		"SetSponsorForGas":        func(a, _ address) error { return drop(sponsor.SetSponsorForGas(option, a, one)) },
		"SetSponsorForCollateral": func(a, _ address) error { return drop(sponsor.SetSponsorForCollateral(option, a)) },
	}
	calls := map[string]func(a, b address) error{
		"GetAdmin":                         func(a, _ address) error { return drop(admin.GetAdmin(nil, a)) },
		"MappedBalance":                    func(a, _ address) error { return drop(cross.MappedBalance(nil, a)) },
		"MappedNonce":                      func(a, _ address) error { return drop(cross.MappedNonce(nil, a)) },
		"ReadVote":                         func(a, _ address) error { return drop(params.ReadVote(nil, a)) },
		"GetSponsorForGas":                 func(a, _ address) error { return drop(sponsor.GetSponsorForGas(nil, a)) },
		"GetSponsoredBalanceForGas":        func(a, _ address) error { return drop(sponsor.GetSponsoredBalanceForGas(nil, a)) },
		"GetSponsoredGasFeeUpperBound":     func(a, _ address) error { return drop(sponsor.GetSponsoredGasFeeUpperBound(nil, a)) },
		"GetSponsorForCollateral":          func(a, _ address) error { return drop(sponsor.GetSponsorForCollateral(nil, a)) },
		"GetSponsoredBalanceForCollateral": func(a, _ address) error { return drop(sponsor.GetSponsoredBalanceForCollateral(nil, a)) },
		"IsWhitelisted":                    func(a, b address) error { return drop(sponsor.IsWhitelisted(nil, a, b)) },
		"IsAllWhitelisted":                 func(a, _ address) error { return drop(sponsor.IsAllWhitelisted(nil, a)) },
		"GetAvailableStoragePoints":        func(a, _ address) error { return drop(sponsor.GetAvailableStoragePoints(nil, a)) },
		"GetStakingBalance":                func(a, _ address) error { return drop(staking.GetStakingBalance(nil, a)) },
		"GetLockedStakingBalance":          func(a, _ address) error { return drop(staking.GetLockedStakingBalance(nil, a, one)) },
		"GetVotePower":                     func(a, _ address) error { return drop(staking.GetVotePower(nil, a, one)) },
	}

	for _, methods := range []map[string]func(a, b address) error{sends, calls} {
		for name, method := range methods {
			assert.ErrorContains(t, method(mainnet, testnet), "mismatch", name)
		}
	}
	for _, name := range []string{"SetAdmin", "AddPrivilegeByAdmin", "RemovePrivilegeByAdmin"} {
		assert.ErrorContains(t, sends[name](testnet, mainnet), "mismatch", name)
	}
	assert.ErrorContains(t, calls["IsWhitelisted"](testnet, mainnet), "mismatch")
	assert.Zero(t, sent)
	assert.Zero(t, called)

	for name, send := range sends {
		assert.NoError(t, send(testnet, unspecified), name)
	}
	assert.Equal(t, len(sends), sent)
	// the response of node is not decoded successfully by some methods, but the network of the addresses is accepted
	for name, call := range calls {
		if err := call(unspecified, testnet); err != nil {
			assert.NotContains(t, err.Error(), "mismatch", name)
		}
	}
	assert.NotZero(t, called)
	assert.Equal(t, cfxaddress.MustNewFromHex(hex), unspecified)
}

// The calldata must be accepted by the node, of which the methods are defined at
// https://github.com/Conflux-Chain/conflux-rust/tree/master/internal_contract/contracts
func TestMethodsMissingInABI(t *testing.T) {
	word := func(value int64) []byte { return common.BigToHash(big.NewInt(value)).Bytes() }
	calldata := func(signature string, args ...[]byte) []byte {
		return append(crypto.Keccak256([]byte(signature))[:4], bytes.Join(args, nil)...)
	}
	var data []byte
	node := mockrpc.New(t, 1, 1)
	node.Handle("cfx_call", func(params []json.RawMessage) (interface{}, error) {
		var request types.CallRequest
		assert.NoError(t, json.Unmarshal(params[0], &request))
		data = hexutil.MustDecode(*request.Data)
		return hexutil.Encode(word(9)), nil
	})
	node.Handle("cfx_sendRawTransaction", func(params []json.RawMessage) (interface{}, error) {
		var raw hexutil.Bytes
		assert.NoError(t, json.Unmarshal(params[0], &raw))
		var tx types.SignedTransaction
		assert.NoError(t, tx.Decode(raw, 1))
		data = tx.UnsignedTransaction.Data
		return "0x1111111111111111111111111111111111111111111111111111111111111111", nil
	})
	node.Return("txpool_nextNonce", "0x7")
	client := sdk.MustNewClient(node.URL)
	client.SetAccountManager(sdk.NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1))

	params, err := NewParamsControl(client)
	assert.NoError(t, err)
	round, err := params.CurrentRound(nil)
	assert.NoError(t, err)
	assert.Equal(t, uint64(9), round)
	assert.Equal(t, calldata("currentRound()"), data)
	stake, err := params.PosStakeForVotes(nil, 3)
	assert.NoError(t, err)
	assert.Equal(t, big.NewInt(9), stake)
	assert.Equal(t, calldata("posStakeForVotes(uint64)", word(3)), data)

	address := cfxaddress.MustNewFromHex("0x8000000000000000000000000000000000000001", 1)
	sponsor, err := NewSponsor(client)
	assert.NoError(t, err)
	points, err := sponsor.GetAvailableStoragePoints(nil, address)
	assert.NoError(t, err)
	assert.Equal(t, big.NewInt(9), points)
	assert.Equal(t, calldata("getAvailableStoragePoints(address)", common.LeftPadBytes(address.MustGetCommonAddress().Bytes(), 32)), data)

	cross, err := NewCrossSpaceCall(client)
	assert.NoError(t, err)
	option := &types.ContractMethodSendOption{Gas: types.NewBigInt(100000), StorageLimit: types.NewUint64(0), GasPrice: types.NewBigInt(1)}
	_, err = cross.DeployEip1820(option)
	assert.NoError(t, err)
	assert.Equal(t, calldata("deployEip1820()"), data)

	pos, err := NewPoSRegister(client)
	assert.NoError(t, err)
	_, err = pos.ReadVote(nil, address)
	assert.ErrorContains(t, err, "ParamsControl.ReadVote")
}
