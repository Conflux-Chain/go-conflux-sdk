package sdk

import (
	"math/big"
	"testing"

	"github.com/Conflux-Chain/go-conflux-sdk/internal/mockrpc"
	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"
	"github.com/stretchr/testify/assert"
)

const payABI = `[{"type":"function","name":"pay","stateMutability":"payable","inputs":[],"outputs":[]}]`

func TestDeployContractChecksReceipt(t *testing.T) {
	const hash = "0x1111111111111111111111111111111111111111111111111111111111111111"
	created := cfxaddress.MustNewFromHex("0x8000000000000000000000000000000000000001", 1)
	reason := "VmError(OutOfGas)"

	cases := map[string]struct {
		status  uint64
		reason  *string
		created *types.Address
		err     string
	}{
		"success":            {0, nil, &created, ""},
		"failed":             {1, &reason, nil, reason},
		"skipped":            {2, nil, nil, "outcome status 2"},
		"success no address": {0, nil, nil, "no contract address"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			node := mockrpc.New(t, 1, 1)
			node.Return("cfx_sendRawTransaction", hash)
			node.Return("cfx_getTransactionReceipt", map[string]interface{}{
				"transactionHash": hash,
				"blockHash":       hash,
				"stateRoot":       hash,
				"outcomeStatus":   types.NewUint64(c.status),
				"txExecErrorMsg":  c.reason,
				"contractCreated": c.created,
			})
			client := MustNewClient(node.URL)
			client.SetAccountManager(NewPrivatekeyAccountManager([]string{"0x0101010101010101010101010101010101010101010101010101010101010101"}, 1))

			option := &types.ContractDeployOption{}
			option.UnsignedTransactionBase = newTxForSign(created).UnsignedTransactionBase
			option.From = nil
			result := client.DeployContract(option, []byte(payABI), []byte{0x60, 0x80})
			<-result.DoneChannel
			if c.err != "" {
				assert.ErrorContains(t, result.Error, c.err)
				assert.Nil(t, result.DeployedContract)
				return
			}
			if !assert.NoError(t, result.Error) {
				return
			}
			assert.Equal(t, created.String(), result.DeployedContract.Address.String())
		})
	}
}

func TestContractWithoutAddressSendsNothing(t *testing.T) {
	node := mockrpc.New(t, 1, 1)
	contract, err := NewContract([]byte(payABI), MustNewClient(node.URL), nil)
	assert.NoError(t, err)
	_, err = contract.GetData("pay")
	assert.NoError(t, err)
	_, err = contract.SendTransaction(&types.ContractMethodSendOption{Value: types.NewBigIntByRaw(big.NewInt(1))}, "pay")
	assert.ErrorContains(t, err, "address is not specified")
}
