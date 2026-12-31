package cfxaddress

import "strings"

// FormatAddressStrToHex format hex or base32 address to hex string, and panics if address is neither of them.
func FormatAddressStrToHex(address string) string {
	if address == "" || strings.HasPrefix(address, "0x") {
		return address
	}
	cfxAddr := MustNewFromBase32(address)
	return cfxAddr.GetHexAddress()
}
