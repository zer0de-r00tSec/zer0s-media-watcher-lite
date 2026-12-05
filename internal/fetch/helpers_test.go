package fetch

import (
	"io"
	"log/slog"
	"time"
)

func slogDiscard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func waitShort() { time.Sleep(50 * time.Millisecond) }
