//go:build js && wasm

package main

import (
	"log/slog"

	"github.com/dhannyell/arasy/examples/bench/meshbench"
	"github.com/dhannyell/arasy/platform/wasm"
)

func main() {
	log := wasm.NewConsoleLogger(slog.LevelInfo)
	game := meshbench.NewGame(meshbench.DefaultCount, log)
	if err := wasm.Run(game, wasm.Options{
		Log: log,
		FrameMetrics: func(m wasm.FrameMetrics) {
			game.Observe(meshbench.Stats{
				FPS: m.FPS, FrameTime: m.FrameTime, P99: m.P99FrameTime,
				CPURender: m.CPURenderTime, Pack: m.CPUTessTime, Upload: m.CPUUploadTime, Encode: m.CPUEncodeTime,
				GPURender: m.GPURenderTime, HasGPU: m.GPUTimingSet,
			})
		},
	}); err != nil {
		log.Error("wasm host failed", "err", err)
	}
}
