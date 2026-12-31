package bind

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Conflux-Chain/go-conflux-sdk/types"
	"github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	rpc "github.com/openweb3/go-rpc-provider"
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
		"hashed": generate("hashed", []string{"Main"}, []string{hashedTopicsABI}, []string{"6080"}, nil),
	}
	assert.Contains(t, codes["linked"], "libAAddr types.Address, libBAddr types.Address, owner common.Address")
	assert.Contains(t, codes["moved"], "libAAddr0 types.Address, libBAddr types.Address, libAAddr common.Address")
	assert.Contains(t, codes["moved"], `"`+patternB+`", libAAddr0)`)
	assert.Contains(t, codes["moved"], `"`+patternA+`", libBAddr)`)
	assert.Contains(t, codes["linked"], "FWithError0(")
	for _, field := range []string{"Items", "Pair", "Point", "Text"} {
		assert.Regexp(t, field+` +common\.Hash`, codes["hashed"])
	}
	assert.Equal(t, 3, strings.Count(codes["hashed"], "if it.sub != nil {"))
	assert.Contains(t, codes["hashed"], "items []common.Hash, pair []common.Hash, point []common.Hash, text []string")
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

const transferABI = `[{"type":"constructor","inputs":[{"name":"owner","type":"address"}]},
	{"type":"function","name":"deposit","stateMutability":"payable","inputs":[],"outputs":[]},
	{"type":"event","name":"Transfer","inputs":[{"name":"from","type":"address","indexed":true},{"name":"to","type":"address","indexed":true},{"name":"value","type":"uint256"}]},
	{"type":"event","name":"Approval","inputs":[{"name":"owner","type":"address","indexed":true},{"name":"spender","type":"address","indexed":true},{"name":"value","type":"uint256"}]}]`

// mockTransactor completes and records the transactions instead of sending them.
type mockTransactor struct {
	ContractBackend
	from     *types.Address
	nonce    *hexutil.Big
	applyErr error
	sent     []types.UnsignedTransaction
}

func (m *mockTransactor) ApplyUnsignedTransactionDefault(tx *types.UnsignedTransaction) error {
	if m.applyErr != nil {
		return m.applyErr
	}
	if tx.From == nil {
		tx.From = m.from
	}
	if tx.Nonce == nil {
		tx.Nonce = m.nonce
	}
	return nil
}

func (m *mockTransactor) SendTransaction(tx types.UnsignedTransaction) (types.Hash, error) {
	m.sent = append(m.sent, tx)
	return "0x01", nil
}

func TestDeployContractBindsAddress(t *testing.T) {
	parsed, err := abi.JSON(strings.NewReader(transferABI))
	assert.NoError(t, err)
	from := cfxaddress.MustNewFromHex("0x1000000000000000000000000000000000000001", 1)
	owner := from.MustGetCommonAddress()

	backend := &mockTransactor{from: &from, nonce: types.NewBigInt(7)}
	tx, hash, contract, err := DeployContract(nil, parsed, []byte{0x60, 0x80}, backend, owner)
	assert.NoError(t, err)
	assert.Equal(t, types.Hash("0x01"), *hash)
	assert.Nil(t, tx.To)
	assert.Len(t, tx.Data, 2+32)

	expected := CreateAddress(from, 7, tx.Data)
	_, _, err = contract.Transact(&TransactOpts{Value: types.NewBigInt(1)}, "deposit")
	assert.NoError(t, err)
	_, _, err = contract.Transfer(nil)
	assert.NoError(t, err)
	assert.Len(t, backend.sent, 3)
	assert.Equal(t, expected, *backend.sent[1].To)
	assert.Equal(t, expected, *backend.sent[2].To)

	// nothing is sent if the address can't be calculated or the transaction can't be completed
	for _, backend := range []*mockTransactor{{from: &from}, {nonce: types.NewBigInt(7)}, {applyErr: errors.New("node error")},
		{from: &from, nonce: types.NewBigIntByRaw(new(big.Int).Lsh(big.NewInt(1), 64))}} {
		_, _, contract, err = DeployContract(nil, parsed, []byte{0x60, 0x80}, backend, owner)
		assert.Error(t, err)
		assert.Nil(t, contract)
		assert.Empty(t, backend.sent)
	}
}

func TestTransactRejectsZeroAddress(t *testing.T) {
	parsed, err := abi.JSON(strings.NewReader(transferABI))
	assert.NoError(t, err)
	opts := &TransactOpts{Value: types.NewBigInt(1)}

	for _, address := range []types.Address{{}, cfxaddress.MustNewFromHex("0x0000000000000000000000000000000000000000", 1)} {
		backend := &mockTransactor{}
		contract := NewBoundContract(address, parsed, backend, backend, backend)

		_, _, err = contract.Transact(opts, "deposit")
		assert.ErrorIs(t, err, ErrZeroAddress)
		_, _, err = contract.RawTransact(opts, []byte{1})
		assert.ErrorIs(t, err, ErrZeroAddress)
		_, _, err = contract.Transfer(opts)
		assert.ErrorIs(t, err, ErrZeroAddress)
		_, err = contract.GenUnsignedTransactionWithError(opts, "deposit")
		assert.ErrorIs(t, err, ErrZeroAddress)
		assert.Empty(t, backend.sent)
	}
}

func TestUnpackLogChecksEventSignature(t *testing.T) {
	parsed, err := abi.JSON(strings.NewReader(transferABI))
	assert.NoError(t, err)
	contract := NewBoundContract(types.Address{}, parsed, nil, nil, nil)

	topic := func(hash common.Hash) types.Hash { return types.Hash(hash.Hex()) }
	from, to := common.HexToAddress("0x1000000000000000000000000000000000000001"), common.HexToAddress("0x1000000000000000000000000000000000000002")
	newLog := func(event string) types.Log {
		return types.Log{
			Topics: []types.Hash{topic(parsed.Events[event].ID), topic(common.BytesToHash(from[:])), topic(common.BytesToHash(to[:]))},
			Data:   common.BigToHash(big.NewInt(5)).Bytes(),
		}
	}

	var transfer struct {
		From, To common.Address
		Value    *big.Int
	}
	assert.NoError(t, contract.UnpackLog(&transfer, "Transfer", newLog("Transfer")))
	assert.Equal(t, from, transfer.From)
	assert.Equal(t, to, transfer.To)
	assert.Equal(t, big.NewInt(5), transfer.Value)
	fields := make(map[string]interface{})
	assert.NoError(t, contract.UnpackLogIntoMap(fields, "Transfer", newLog("Transfer")))
	assert.Equal(t, map[string]interface{}{"from": from, "to": to, "value": big.NewInt(5)}, fields)

	for _, c := range []struct {
		event string
		log   types.Log
		err   error
	}{
		{"Transfer", newLog("Approval"), ErrEventSignatureMismatch},
		{"Transfer", types.Log{Data: newLog("Transfer").Data}, ErrNoEventSignature},
		{"Unknown", newLog("Transfer"), nil},
	} {
		transfer.Value = nil
		err := contract.UnpackLog(&transfer, c.event, c.log)
		assert.Error(t, err)
		assert.Nil(t, transfer.Value)
		fields := make(map[string]interface{})
		errOfMap := contract.UnpackLogIntoMap(fields, c.event, c.log)
		assert.Error(t, errOfMap)
		assert.Empty(t, fields)
		if c.err != nil {
			assert.ErrorIs(t, err, c.err)
			assert.ErrorIs(t, errOfMap, c.err)
		}
	}
}

// Any value from the input must not add code to the generated code.
func TestBindRejectsInjection(t *testing.T) {
	const code = "\nX struct{}\nfunc init() { panic(1) }\n//"
	quote := func(s string) string {
		encoded, err := json.Marshal(s)
		assert.NoError(t, err)
		return string(encoded)
	}
	function := func(name, mutability, inputs, outputs string) string {
		return `[{"type":"function","name":` + quote(name) + `,"stateMutability":` + quote(mutability) + `,"inputs":[` + inputs + `],"outputs":[` + outputs + `]}]`
	}
	param := func(name, kind string) string {
		return `{"name":` + quote(name) + `,"type":` + quote(kind) + `}`
	}
	tuple := func(kind, structName, field, fieldType string) string {
		return `{"name":"p","type":` + quote(kind) + `,"internalType":` + quote("struct "+structName) + `,"components":[` + param(field, fieldType) + `]}`
	}
	event := func(name, input string) string {
		return `[{"type":"event","name":` + quote(name) + `,"inputs":[` + input + `]}]`
	}

	for name, abiJSON := range map[string]string{
		"method name":      function("f"+code, "view", "", ""),
		"state mutability": function("f", "view"+code, "", ""),
		"input name":       function("f", "view", param("a"+code, "uint256"), ""),
		"input type":       function("f", "view", param("a", "bool"+code), ""),
		"array type":       function("f", "view", param("a", "bool[1"+code+"]"), ""),
		"output name":      function("f", "view", "", param("a"+code, "uint256")),
		"output type":      function("f", "view", "", param("a", "string"+code)),
		"struct name":      function("f", "view", tuple("tuple", "S"+code, "a", "bool"), ""),
		"struct field":     function("f", "view", tuple("tuple[]", "S", "a", "bool"+code), ""),
		"constructor":      `[{"type":"constructor","inputs":[` + param("a"+code, "uint256") + `]}]`,
		"fallback":         `[{"type":"fallback","stateMutability":` + quote("payable"+code) + `}]`,
		"event name":       event("E"+code, ""),
		"event input":      event("E", param("a"+code, "uint256")),
		"event input type": event("E", param("a", "bytes"+code)),
	} {
		_, err := Bind([]string{"Main"}, []string{abiJSON}, []string{"6080"}, nil, "main", LangGo, nil, nil)
		assert.ErrorContains(t, err, "invalid", name)
	}

	_, err := Bind([]string{"Main" + code}, []string{depositABI}, []string{""}, nil, "main", LangGo, nil, nil)
	assert.ErrorContains(t, err, "invalid contract name")
	_, err = Bind([]string{"Main"}, []string{depositABI}, []string{""}, nil, "main", LangGo, map[string]string{"ab": "Lib" + code}, nil)
	assert.ErrorContains(t, err, "invalid library name")

	// the strings which are not used as identifiers are escaped
	const escape = "\\\"\nfunc init() { panic(1) }\nvar _ = \""
	abiJSON := `[{"type":"function","name":"f","stateMutability":"view","inputs":[{"name":"a","type":"uint256","internalType":` + quote(escape) + `}],"outputs":[]}]`
	generated, err := Bind([]string{"Main"}, []string{abiJSON}, []string{"60" + escape}, []map[string]string{{"f" + escape: "01" + escape}}, "main", LangGo, nil, nil)
	assert.NoError(t, err)
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", generated, 0)
	assert.NoError(t, err)
	for _, decl := range file.Decls {
		if function, ok := decl.(*ast.FuncDecl); ok {
			assert.NotEqual(t, "init", function.Name.Name)
		}
	}
}

func TestBindRenamesInvalidGoIdentifiers(t *testing.T) {
	const abiJSON = `[{"type":"function","name":"$mint","stateMutability":"nonpayable","inputs":[],"outputs":[]},
		{"type":"function","name":"total","stateMutability":"view","inputs":[],"outputs":[{"name":"$total","type":"uint256"}]},
		{"type":"event","name":"$Minted","inputs":[]}]`
	bind := func(aliases map[string]string) (string, error) {
		return Bind([]string{"Main"}, []string{abiJSON}, []string{""}, nil, "main", LangGo, nil, aliases)
	}

	generated, err := bind(map[string]string{"$mint": "mint", "$Minted": "minted"})
	assert.NoError(t, err)
	assert.Contains(t, generated, `contract.Transact(opts, "$mint")`)
	assert.Contains(t, generated, "ParseMinted(")

	for _, aliases := range []map[string]string{{"$mint": "mint"}, {"$Minted": "minted"}, {"$mint": "a b", "$Minted": "minted"}} {
		_, err = bind(aliases)
		assert.ErrorContains(t, err, "use --alias for renaming")
	}
}

const hashedTopicsABI = `[
	{"type":"event","name":"Arrays","inputs":[
		{"name":"items","type":"uint256[]","indexed":true},
		{"name":"pair","type":"address[2]","indexed":true},
		{"name":"value","type":"uint256","indexed":false}]},
	{"type":"event","name":"Tuple","inputs":[
		{"name":"point","type":"tuple","indexed":true,"internalType":"struct Main.Point","components":[{"name":"x","type":"uint256"},{"name":"y","type":"uint256"}]},
		{"name":"value","type":"uint256","indexed":false}]},
	{"type":"event","name":"Mixed","anonymous":false,"inputs":[
		{"name":"items","type":"uint256[]","indexed":true},
		{"name":"pair","type":"address[2]","indexed":true},
		{"name":"point","type":"tuple","indexed":true,"internalType":"struct Main.Point","components":[{"name":"x","type":"uint256"},{"name":"y","type":"uint256"}]},
		{"name":"text","type":"string","indexed":true}]}]`

// The topics of indexed arrays and tuples are hashes.
func TestUnpackLogWithHashedTopics(t *testing.T) {
	parsed, err := abi.JSON(strings.NewReader(hashedTopicsABI))
	assert.NoError(t, err)
	contract := NewBoundContract(types.Address{}, parsed, nil, nil, nil)
	hash1, hash2 := common.HexToHash("0x01"), common.HexToHash("0x02")
	newLog := func(event string, topics ...common.Hash) types.Log {
		log := types.Log{Topics: []types.Hash{types.Hash(parsed.Events[event].ID.Hex())}, Data: common.BigToHash(big.NewInt(5)).Bytes()}
		for _, topic := range topics {
			log.Topics = append(log.Topics, types.Hash(topic.Hex()))
		}
		return log
	}

	var arrays struct {
		Items, Pair common.Hash
		Value       *big.Int
	}
	assert.NoError(t, contract.UnpackLog(&arrays, "Arrays", newLog("Arrays", hash1, hash2)))
	assert.Equal(t, hash1, arrays.Items)
	assert.Equal(t, hash2, arrays.Pair)
	assert.Equal(t, big.NewInt(5), arrays.Value)

	var tuple struct {
		Point common.Hash
		Value *big.Int
	}
	assert.NoError(t, contract.UnpackLog(&tuple, "Tuple", newLog("Tuple", hash1)))
	assert.Equal(t, hash1, tuple.Point)
	fields := make(map[string]interface{})
	assert.NoError(t, contract.UnpackLogIntoMap(fields, "Tuple", newLog("Tuple", hash1)))
	assert.Equal(t, map[string]interface{}{"point": hash1, "value": big.NewInt(5)}, fields)
	// the ABI is not changed
	assert.Equal(t, uint8(abi.TupleTy), parsed.Events["Tuple"].Inputs[0].Type.T)

	// the struct generated by old versions
	var old struct {
		Items []*big.Int
		Pair  [2]common.Address
		Value *big.Int
	}
	assert.ErrorContains(t, contract.UnpackLog(&old, "Arrays", newLog("Arrays", hash1, hash2)), "re-generate")
	var missing struct{ Value *big.Int }
	assert.ErrorContains(t, contract.UnpackLog(&missing, "Arrays", newLog("Arrays", hash1, hash2)), "not found")
}

type mockFilterer struct {
	filter types.LogFilter
	logs   []types.Log
}

func (m *mockFilterer) GetLogs(filter types.LogFilter) ([]types.Log, error) {
	m.filter = filter
	return m.logs, nil
}

func (m *mockFilterer) SubscribeLogs(chan types.SubscriptionLog, types.LogFilter) (*rpc.ClientSubscription, error) {
	return nil, errors.New("not supported")
}

func TestFilterLogsReturnsAllLogs(t *testing.T) {
	parsed, err := abi.JSON(strings.NewReader(hashedTopicsABI))
	assert.NoError(t, err)

	for _, count := range []int{0, 1, 128, 129, 1000} {
		filterer := &mockFilterer{logs: make([]types.Log, count)}
		for i := range filterer.logs {
			filterer.logs[i].Data = big.NewInt(int64(i)).Bytes()
		}
		contract := NewBoundContract(types.Address{}, parsed, nil, nil, filterer)

		done := make(chan chan types.Log, 1)
		go func() {
			logs, err := contract.FilterLogs(nil, "Arrays", []interface{}{common.HexToHash("0x01")})
			assert.NoError(t, err)
			done <- logs
		}()
		select {
		case logs := <-done:
			assert.Len(t, logs, count)
			for i := 0; i < count; i++ {
				assert.Equal(t, big.NewInt(int64(i)).Bytes(), []byte((<-logs).Data))
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("blocked by %v logs", count)
		}
		assert.Equal(t, []types.Hash{types.Hash(common.HexToHash("0x01").Hex())}, filterer.filter.Topics[1])
	}
}
