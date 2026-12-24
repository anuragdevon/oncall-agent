package model

import (
	"errors"
	"fmt"
	"testing"
)

func TestKindOf(t *testing.T) {
	err := fmt.Errorf("wrapped: %w", &Error{Kind: RateLimited, Msg: "slow down"})
	if got := KindOf(err); got != RateLimited {
		t.Errorf("wrapped error: %s", got)
	}
	if got := KindOf(errors.New("connection reset")); got != Transient {
		t.Errorf("unclassified error: %s, want transient so it is retried a bounded number of times", got)
	}
}
