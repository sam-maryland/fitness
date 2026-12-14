package sqlite_test

import (
	"path/filepath"
	"testing"

	"github.com/sam-maryland/fitness/internal/model"
	"github.com/sam-maryland/fitness/internal/store"
	"github.com/sam-maryland/fitness/internal/store/sqlite"
	"github.com/sam-maryland/fitness/internal/store/storetest"
)

func open(t *testing.T, path string) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store {
		s := open(t, filepath.Join(t.TempDir(), "nested", "fitness.db"))
		t.Cleanup(func() { s.Close() })
		return s
	})
}

// Data survives a close and reopen, and reopening doesn't re-run migrations.
func TestReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fitness.db")
	s := open(t, path)
	if _, err := s.UpsertMetrics([]model.DailyMetric{{Date: "2026-12-01", Metric: model.MetricHRV, Value: 40}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = open(t, path)
	defer s.Close()
	c, err := s.Counts()
	if err != nil {
		t.Fatal(err)
	}
	if c.MetricRows != 1 {
		t.Fatalf("after reopen metric rows = %d, want 1", c.MetricRows)
	}
}
