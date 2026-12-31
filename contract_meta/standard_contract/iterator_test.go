package standardcontract

import (
	"math/big"
	"testing"

	sdk "github.com/Conflux-Chain/go-conflux-sdk"
	"github.com/Conflux-Chain/go-conflux-sdk/internal/mockrpc"
	"github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
)

// The iterator returned by FilterXXX has no subscription.
func TestCloseIteratorOfFilteredLogs(t *testing.T) {
	address := cfxaddress.MustNewFromHex("0x8000000000000000000000000000000000000001", 1)
	word := func(value int64) string { return common.BigToHash(big.NewInt(value)).Hex() }
	log := map[string]interface{}{
		"address": address,
		"topics":  []string{crypto.Keccak256Hash([]byte("Transfer(address,address,uint256)")).Hex(), word(1), word(2)},
		"data":    word(5),
	}
	logs := make([]interface{}, 129)
	for i := range logs {
		logs[i] = log
	}
	node := mockrpc.New(t, 1, 1)
	node.Return("cfx_getLogs", logs)

	erc20, err := NewERC20(address, sdk.MustNewClient(node.URL))
	assert.NoError(t, err)
	iterator, err := erc20.FilterTransfer(nil, nil, nil)
	assert.NoError(t, err)
	count := 0
	for iterator.Next() {
		assert.Equal(t, big.NewInt(5), iterator.Event.Value)
		count++
	}
	assert.NoError(t, iterator.Error())
	assert.Equal(t, len(logs), count)
	assert.NoError(t, iterator.Close())
}
