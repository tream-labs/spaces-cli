package cli

import (
	"encoding/json"
	"testing"
)

const listJSON = `[
 {"identifier":"sync_A","name":"other","alpha":{"protocol":"local","path":"/Users/dev/code/other"},
  "beta":{"protocol":"ssh","host":"space-main","path":"/home/ec2-user/code/other"},"status":"watching","successfulCycles":3},
 {"identifier":"sync_B","name":"shop","alpha":{"protocol":"local","path":"/Users/dev/code/shop"},
  "beta":{"protocol":"ssh","host":"space-main","path":"/home/ec2-user/code/shop"},
  "ignore":{"paths":["node_modules","build"]},"paused":true,"status":"staging-beta",
  "conflicts":[{"root":"x"}]}
]`

func TestFindSyncMatchesFolderHostAndRemotePath(t *testing.T) {
	var sessions []mutagenSession
	if err := json.Unmarshal([]byte(listJSON), &sessions); err != nil {
		t.Fatal(err)
	}

	found := findSync(sessions, "/Users/dev/code/shop", "space-main", "/home/ec2-user/code/shop/")
	if found == nil || found.Identifier != "sync_B" {
		t.Fatalf("got %+v", found)
	}
	if !found.Paused || len(found.Conflicts) != 1 || len(found.Ignore.Paths) != 2 {
		t.Errorf("fields not read: %+v", found)
	}
	if findSync(sessions, "/Users/dev/code/shop", "space-other", "/home/ec2-user/code/shop") != nil {
		t.Error("a session to a different space must not match")
	}
	if findSync(sessions, "/Users/dev/code/shop", "space-main", "/home/ec2-user/elsewhere") != nil {
		t.Error("a session to a different remote folder must not match")
	}
}

func TestSameIgnoresDisregardsOrder(t *testing.T) {
	if !sameIgnores([]string{"b", "a"}, []string{"a", "b"}) {
		t.Error("order should not matter")
	}
	if sameIgnores([]string{"a"}, []string{"a", "b"}) {
		t.Error("different lists reported the same")
	}
	if !sameIgnores(nil, []string{}) {
		t.Error("no ignores and an empty list are the same")
	}
}
