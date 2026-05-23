package app

import (
	"encoding/json"
	"fmt"
	"os"
)

func Ternary[T any](condition bool, ifTrue T, ifFalse T) T {
	if condition {
		return ifTrue
	}
	return ifFalse
}

func Assert(condition bool, format string, a ...any) {
	if condition {
		return
	}

	msg := fmt.Sprintf("Assertion Failed: "+format+"\n", a...)

	panic(msg)
}

func MarshalFile[T any](filepath string) (result T, err error) {
	f, err := os.Open(filepath)
	if err != nil {
		return
	}

	err = json.NewDecoder(f).Decode(&result)
	return
}
