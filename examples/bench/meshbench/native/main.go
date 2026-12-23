//go:build (windows || linux || darwin) && (amd64 || arm64)

package main

import (
	"flag"
	"log/slog"
	"os"

	"github.com/dhannyell/arasy/examples/bench/meshbench"
	"github.com/dhannyell/arasy/platform/native"
)

func main() {
	count := flag.Int("count", meshbench.DefaultCount, "number of 3D objects")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	game := meshbench.NewGame(*count, log)
	if err := native.Run(game, native.Options{
		Title:     "Mesh Benchmark",
		Width:     1920,
		Height:    1080,
		Log:       log,
		GPUTiming: true,
		VSync:     native.VSyncOff,
		FrameMetrics: func(m native.FrameMetrics) {
			game.Observe(meshbench.Stats{
				FPS: m.FPS, FrameTime: m.FrameTime, P99: m.P99FrameTime,
				CPURender: m.CPURenderTime, Pack: m.CPUTessTime, Upload: m.CPUUploadTime, Encode: m.CPUEncodeTime,
				GPURender: m.GPURenderTime, HasGPU: m.GPUTimingSet,
			})
		},
	}); err != nil {
		log.Error("native host error", "err", err)
		os.Exit(1)
	}
}
