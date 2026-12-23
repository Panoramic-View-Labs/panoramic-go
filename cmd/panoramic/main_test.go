package main

import (
	"errors"
	"flag"
	"testing"
)

func TestSubcommandHelpContracts(t *testing.T) {
	if err := runVerify([]string{"--help"}); err != nil {
		t.Fatalf("runVerify --help returned unexpected error: %v", err)
	}
	if err := runVerify([]string{"z3", "--help"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("runVerify z3 --help = %v, want flag.ErrHelp", err)
	}
	if err := runGates([]string{"--help"}); err != nil {
		t.Fatalf("runGates --help returned unexpected error: %v", err)
	}
	if err := runEnv([]string{"--help"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("runEnv --help = %v, want flag.ErrHelp", err)
	}
}
