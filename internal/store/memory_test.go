package store_test

import (
	"testing"

	"github.com/Silentt9879/eranos/internal/store"
	"github.com/Silentt9879/eranos/internal/store/storetest"
)

func TestMemory(t *testing.T) {
	storetest.Run(t, func(*testing.T) store.Store { return store.NewMemory() })
}
