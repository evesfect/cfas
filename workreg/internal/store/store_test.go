package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestClaimRegistersNewParticipant(t *testing.T) {
	t.Parallel()
	s, err := Open(filepath.Join(t.TempDir(), "workreg.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err := s.Claim(ctx, "game", "claude:7", 12, nil, time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM participants WHERE id = 'claude:7'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("participants with id claude:7 = %d (err %v), want 1", n, err)
	}
}
