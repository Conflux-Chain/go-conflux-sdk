package unit

import (
	"math/big"
	"testing"

	"github.com/shopspring/decimal"
	"gotest.tools/assert"
)

func TestNewDripFromString(t *testing.T) {
	source := []struct {
		in       string
		out      *Drip
		isOutErr bool
	}{
		{
			in:  "1",
			out: NewDrip(big.NewInt(1)),
		},
		{
			in:  "1 Drip",
			out: NewDrip(big.NewInt(1)),
		},
		{
			in:       "1.1 Drip",
			isOutErr: true,
		},
		{
			in:  "0123",
			out: NewDrip(big.NewInt(123)),
		},
		{
			in:       "0x10",
			isOutErr: true,
		},
		{
			in:       "1_000",
			isOutErr: true,
		},
		{
			in:  "1.1 uCFX",
			out: NewDrip(big.NewInt(1100000000000)),
		},
		{
			in:       "1 uCFX .",
			isOutErr: true,
		},
	}

	for _, v := range source {
		actual, e := NewDripFromString(v.in)

		assert.Equal(t, v.isOutErr, e != nil)

		if !v.isOutErr && actual.Cmp(v.out) != 0 {
			t.Fatal("in:", v.in, "out:", v.out, "actual:", actual)
		}
	}

}

func TestDripParseFromError(t *testing.T) {
	drip := NewDrip(big.NewInt(777))
	assert.Assert(t, drip.ParseFromCFX(decimal.RequireFromString("1.0000000000000000001")) != nil)
	assert.Equal(t, 0, drip.BigInt().Cmp(big.NewInt(777)))

	assert.NilError(t, drip.ParseFrom(decimal.RequireFromString("1.5"), UNIT_KDrip))
	assert.Equal(t, 0, drip.BigInt().Cmp(big.NewInt(1500)))
}
