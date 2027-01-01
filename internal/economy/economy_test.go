package economy_test

import (
	"testing"

	"github.com/Moustafa-Elgammal/gamewarden/internal/economy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/economy/economytest"
)

func TestMemoryContract(t *testing.T) {
	economytest.Run(t, func(*testing.T) economytest.Store { return economy.NewMemory() })
}
