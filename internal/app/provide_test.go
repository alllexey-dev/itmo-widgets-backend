package app

import (
	"fmt"
	"testing"
)

type testGreeter interface{ Greet() string }

type testHello struct{}

func (testHello) Greet() string { return "hello" }

func TestProvideBindsByInterfaceType(t *testing.T) {
	a := &App{}
	if got := provided[testGreeter](a); got != nil {
		t.Fatalf("a port nobody published is %v, want nil", got)
	}
	provide[testGreeter](a, testHello{})
	if got := provided[testGreeter](a); got == nil || got.Greet() != "hello" {
		t.Fatalf("published port is %v", got)
	}
	// Another interface the same value satisfies is a different port.
	if got := provided[fmt.Stringer](a); got != nil {
		t.Fatalf("an unrelated port is %v, want nil", got)
	}
}

func TestProvideTwicePanics(t *testing.T) {
	a := &App{}
	provide[testGreeter](a, testHello{})
	defer func() {
		if recover() == nil {
			t.Fatal("publishing a port twice did not panic")
		}
	}()
	provide[testGreeter](a, testHello{})
}
