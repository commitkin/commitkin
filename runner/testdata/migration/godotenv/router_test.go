package router

import "testing"

func TestExpress(t *testing.T) {
	got, err := Destination("ROUTE=express")
	if err != nil || got != "priority" {
		t.Fatalf("destination %q, error %v", got, err)
	}
}
