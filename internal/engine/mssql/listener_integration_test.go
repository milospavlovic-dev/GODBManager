//go:build integration

package mssql

import (
	"context"
	"testing"
)

// In a group without a cluster the listener is the address of the server
// itself, and a direct connection is not one that moves.
func TestInfoDirectConnection(t *testing.T) {
	for name, s := range openHA(t) {
		if i, err := s.Info(context.Background()); err != nil || i.ServerName != name || i.Listener != "" {
			t.Errorf("%s: %+v, %v", name, i, err)
		}
	}
}
