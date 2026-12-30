package bulk

import (
	"errors"
	"fmt"
	"strings"
)

// ErrNullResponse is the error of a request in BulkCaller if the node responds null, which means the requested one is not
// found, for example the block doesn't exist or the transaction is not executed. The result is meaningless in this case.
var ErrNullResponse = errors.New("the node responded null")

type ErrBulkEstimate map[int]*ErrEstimate

func (e ErrBulkEstimate) Error() string {
	msgs := []string{}
	for k, v := range e {
		msg := fmt.Sprintf("%v: %v", k, v.Error())
		msgs = append(msgs, msg)
	}
	return strings.Join(msgs, "\n")
}

type ErrEstimate struct {
	Inner error
}

func (e ErrEstimate) Error() string {
	return fmt.Sprintf("estimate error: %v", e.Inner.Error())
}
