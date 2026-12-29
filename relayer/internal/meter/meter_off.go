//go:build !faults

package meter

import (
	"context"
	"time"
)

// In is ctx: this build measures nothing.
func In(ctx context.Context, _ string) (context.Context, func()) { return ctx, func() {} }

// Since does nothing.
func Since(string, time.Time) {}

// Read does nothing.
func Read(context.Context, [32]byte, string, time.Time) {}

// Cache does nothing.
func Cache([32]byte, string, time.Time) {}

// Event does nothing.
func Event(string, string, int64) {}

// First does nothing.
func First(string, string, int64) {}
