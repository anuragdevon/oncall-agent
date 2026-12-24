package model

import (
	"errors"
	"fmt"
)

func sprint(f string, v any) string { return fmt.Sprintf(f, v) }

func asError(err error, e **Error) bool { return errors.As(err, e) }
