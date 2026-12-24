package abiutil

import (
	"encoding/hex"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"gotest.tools/assert"
)

func TestDecodeErrData(t *testing.T) {
	data, err := hex.DecodeString("08c379a0000000000000000000000000000000000000000000000000000000000000002000000000000000000000000000000000000000000000000000000000000000294552433732313a206f776e657220717565727920666f72206e6f6e6578697374656e7420746f6b656e0000000000000000000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	res, err := DecodeErrData(data)
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, res, "ERC721: owner query for nonexistent token")
}

func TestDecodeParameters(t *testing.T) {
	// DecodeParameters must not depend on whether DecodeErrData has been called
	errorABI = nil

	contract, err := abi.JSON(strings.NewReader(`[
		{"type":"constructor","inputs":[{"name":"owner","type":"uint256"}]},
		{"type":"function","name":"transfer","inputs":[{"name":"to","type":"address"},{"name":"amount","type":"uint256"}]}]`))
	assert.NilError(t, err)

	to := common.HexToAddress("0x1cecb4a2922b7007e236daf0c797de6e55496e84")
	data, err := contract.Methods["transfer"].Inputs.Pack(to, big.NewInt(100))
	assert.NilError(t, err)
	params, err := DecodeParameters(&contract, "transfer", data)
	assert.NilError(t, err)
	assert.Equal(t, 2, len(params))
	assert.Equal(t, to, params[0])
	assert.Equal(t, 0, params[1].(*big.Int).Cmp(big.NewInt(100)))

	params, err = DecodeParameters(&contract, "", data[32:])
	assert.NilError(t, err)
	assert.Equal(t, 1, len(params))

	_, err = DecodeParameters(&contract, "unknown", data)
	assert.ErrorContains(t, err, "unknown")
}
