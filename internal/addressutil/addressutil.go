// Package addressutil contains the address helpers shared by packages of the sdk.
package addressutil

import "github.com/Conflux-Chain/go-conflux-sdk/types/cfxaddress"

// CompletedCopy returns a copy of the address of which the network is completed by networkID, and returns error if the
// address belongs to another network. The input address, which may be shared with users, is never changed.
func CompletedCopy(address *cfxaddress.Address, networkID uint32) (*cfxaddress.Address, error) {
	if address == nil {
		return nil, nil
	}
	completed := *address
	if err := completed.CompleteByNetworkID(networkID); err != nil {
		return nil, err
	}
	return &completed, nil
}
