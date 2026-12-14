package store_test

import (
	"testing"

	"github.com/sam-maryland/fitness/internal/store"
	"github.com/sam-maryland/fitness/internal/store/storetest"
)

func TestMemContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store { return store.NewMem() })
}
