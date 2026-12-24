package bind

import (
	"encoding/json"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/assert"
)

const depositABI = `[{"type":"function","name":"deposit","stateMutability":"payable","inputs":[{"name":"amount","type":"uint256"}],"outputs":[]}]`

func TestGenWithErrorWhenPackFails(t *testing.T) {
	parsed, err := abi.JSON(strings.NewReader(depositABI))
	assert.NoError(t, err)
	address := cfxaddress.MustNewFromHex("0x8000000000000000000000000000000000000001", 1)
	contract := NewBoundContract(address, parsed, nil, nil, nil)
	opts := &TransactOpts{Value: types.NewBigInt(1000)}

	for _, param := range []interface{}{"not a number", big.NewInt(-1)} {
		tx, err := contract.GenUnsignedTransactionWithError(opts, "deposit", param)
		assert.Error(t, err)
		assert.Equal(t, types.UnsignedTransaction{}, tx)

		_, err = contract.GenRequestWithError(nil, "deposit", param)
		assert.Error(t, err)
	}

	// abi.Pack regards the empty name as constructor
	_, err = contract.GenUnsignedTransactionWithError(opts, "")
	assert.ErrorContains(t, err, "empty")
	_, err = contract.GenRequestWithError(nil, "")
	assert.ErrorContains(t, err, "empty")

	tx, err := contract.GenUnsignedTransactionWithError(opts, "deposit", big.NewInt(1))
	assert.NoError(t, err)
	assert.Len(t, tx.Data, 4+32)
	assert.Equal(t, contract.GenUnsignedTransaction(opts, "deposit", big.NewInt(1)), tx)

	request, err := contract.GenRequestWithError(nil, "deposit", big.NewInt(1))
	assert.NoError(t, err)
	assert.Equal(t, contract.GenRequest(nil, "deposit", big.NewInt(1)), request)
}

func TestLinkLibrary(t *testing.T) {
	pattern := strings.Repeat("ab", 17)
	bytecode := "0x60__$" + pattern + "$__61__$" + pattern + "$__"
	library := cfxaddress.MustNewFromHex("0x8000000000000000000000000000000000000001", 1)

	linked, err := LinkLibrary(bytecode, pattern, library)
	assert.NoError(t, err)
	hexAddress := "8000000000000000000000000000000000000001"
	assert.Equal(t, "0x60"+hexAddress+"61"+hexAddress, linked)

	_, err = LinkLibrary(bytecode, pattern, types.Address{})
	assert.Error(t, err)
	_, err = LinkLibrary("0x60", pattern, library)
	assert.Error(t, err)
}

func TestDecodeBytecode(t *testing.T) {
	code, err := DecodeBytecode("0x6080")
	assert.NoError(t, err)
	assert.Equal(t, []byte{0x60, 0x80}, code)

	for _, invalid := range []string{"0x60__$" + strings.Repeat("ab", 17) + "$__6080", "0x608", "0x60zz", "6080"} {
		_, err = DecodeBytecode(invalid)
		assert.Error(t, err)
	}
}

// The generated code must be able to compile, including the contract which depends on libraries, the one without
// any call method, and the one of which the method name conflicts with the generated name.
func TestGeneratedCodeCompiles(t *testing.T) {
	patternA, patternB := strings.Repeat("ab", 17), strings.Repeat("cd", 17)
	mainABI := `[{"type":"constructor","inputs":[{"name":"owner","type":"address"}]},
		{"type":"function","name":"f","stateMutability":"nonpayable","inputs":[],"outputs":[]},
		{"type":"function","name":"fWithError","stateMutability":"nonpayable","inputs":[],"outputs":[]}]`
	libABI := `[{"type":"function","name":"pair","stateMutability":"view","inputs":[{"name":"id","type":"uint256"}],
		"outputs":[{"name":"a","type":"uint256"},{"name":"b","type":"uint256"}]}]`

	generate := func(pkg string, names, abis, bins []string, libs map[string]string) string {
		code, err := Bind(names, abis, bins, nil, pkg, LangGo, libs, nil)
		assert.NoError(t, err)
		return code
	}
	codes := map[string]string{
		"linked": generate("linked", []string{"Main", "LibA", "LibB"}, []string{mainABI, libABI, libABI},
			[]string{"60__$" + patternA + "$__61__$" + patternB + "$__", "6080", "6080"},
			map[string]string{patternA: "LibA", patternB: "LibB"}),
		// the patterns are swapped, and a constructor param has the same name as the one of library
		"moved": generate("moved", []string{"Main", "LibA", "LibB"}, []string{strings.Replace(mainABI, "owner", "libAAddr", 1), libABI, libABI},
			[]string{"60__$" + patternA + "$__61__$" + patternB + "$__", "6080", "6080"},
			map[string]string{patternA: "LibB", patternB: "LibA"}),
		"nocall": generate("nocall", []string{"Main"}, []string{depositABI}, []string{"6080"}, nil),
	}
	assert.Contains(t, codes["linked"], "libAAddr types.Address, libBAddr types.Address, owner common.Address")
	assert.Contains(t, codes["moved"], "libAAddr0 types.Address, libBAddr types.Address, libAAddr common.Address")
	assert.Contains(t, codes["moved"], `"`+patternB+`", libAAddr0)`)
	assert.Contains(t, codes["moved"], `"`+patternA+`", libBAddr)`)
	assert.Contains(t, codes["linked"], "FWithError0(")
	for _, code := range codes {
		assert.Contains(t, code, "bind.DecodeBytecode(")
		assert.NotContains(t, code, "common.FromHex(")
	}

	// the addresses of libraries with the same name can't be told apart
	_, err := Bind([]string{"Main", "LibA"}, []string{mainABI, libABI}, []string{"60__$" + patternA + "$__61__$" + patternB + "$__", "6080"},
		nil, "same", LangGo, map[string]string{patternA: "LibA", patternB: "LibA"}, nil)
	assert.ErrorContains(t, err, "same name LibA")

	// it must be in the module so as to import the sdk
	dir, err := os.MkdirTemp(".", "testgen")
	assert.NoError(t, err)
	defer os.RemoveAll(dir)
	for pkg, code := range codes {
		assert.NoError(t, os.Mkdir(filepath.Join(dir, pkg), 0755))
		assert.NoError(t, os.WriteFile(filepath.Join(dir, pkg, "binding.go"), []byte(code), 0644))
	}

	output, err := exec.Command("go", "build", "./"+dir+"/...").CombinedOutput()
	assert.NoError(t, err, string(output))
}

// The data is from a transaction on mainnet which deployed a contract.
func TestCreateAddress(t *testing.T) {
	content, err := os.ReadFile("testdata/deploy_tx.json")
	assert.NoError(t, err)
	var tx types.Transaction
	assert.NoError(t, json.Unmarshal(content, &tx))

	data, err := hexutil.Decode(tx.Data)
	assert.NoError(t, err)
	assert.Equal(t, *tx.ContractCreated, CreateAddress(tx.From, tx.Nonce.ToInt().Uint64(), data))
}
