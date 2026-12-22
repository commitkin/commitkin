package router

import (
	"encoding/json"
	"os"
	"testing"
)

func TestCommitkinWorkflow(t *testing.T) {
	results := map[string]string{}
	for label, config := range map[string]string{"ordinary": "ROUTE=standard", "annotated": "ROUTE=express#weekday"} {
		got, err := Destination(config)
		if err != nil {
			t.Fatal(err)
		}
		results[label] = got
	}
	data, err := json.Marshal(results)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("/tmp/observations.json", data, 0600); err != nil {
		t.Fatal(err)
	}
}
