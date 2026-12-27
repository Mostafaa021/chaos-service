package memory

import (
	"testing"

	"github.com/Mostafaa021/chaos-service/internal/storage"
	"github.com/Mostafaa021/chaos-service/internal/storage/storagetest"
)

func TestConformance(t *testing.T) {
	storagetest.Run(t, func(*testing.T) storage.Store { return New() })
}

func TestControlConformance(t *testing.T) {
	storagetest.RunControl(t, func(*testing.T) storage.ControlStore { return New() })
}
