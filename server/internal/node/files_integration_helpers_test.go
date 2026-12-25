package node

import (
	"errors"
	"testing"
)

func TestReadFileRefusesICloud(t *testing.T) {
	n := &Node{home: t.TempDir()}
	if _, err := n.fileService().Read("/Users/x/Library/Mobile Documents/com~apple~CloudDocs/a", "", 0, false); !errors.Is(err, errICloud) {
		t.Fatalf("iCloud path should be refused: %v", err)
	}
}
