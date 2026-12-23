package raster

import (
	"fmt"
	"image"
	"image/color/palette"
	"image/draw"
	"image/gif"
	"image/png"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/dhannyell/arasy/asset/pixel"
	"github.com/dhannyell/arasy/asset/typeface"
	"github.com/dhannyell/arasy/internal/render/slugcore"
	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/render"
	"github.com/dhannyell/arasy/runtime"
)

// Options configures an offline raster render run.
type Options struct {
	Width   int
	Height  int
	Frames  int     // number of simulation frames to render for animated outputs
	FrameDT float64 // seconds per frame
	PNG     string  // output path for a single PNG of the initial frame; empty = skip
	// Settle is how many seconds of simulation to run before the single
	// PNG is taken. The default of zero renders the frame the game opens
	// on, which is the wrong frame for anything that has not happened
	// yet: an emitter has emitted nothing at t=0, a fade has not begun
	// and an animation is on its first cell. Settling costs a few
	// hundred cheap sim steps and no encoding, unlike rendering a whole
	// sequence to look at one moment of it.
	GIF       string  // output path for an animated GIF; empty = skip
	FramesDir string  // output directory for frame-0000.png sequence; empty = skip
	Settle    float64 // seconds of simulation to run before the single PNG
	Log       *slog.Logger
	// GlyphOutlines enables text from glyph outlines, for render.GlyphSlug and
	// render.GlyphAuto. Set it to slug.Outlines. If it is nil, all text uses the
	// glyph atlas.
	GlyphOutlines slugcore.Factory
}

// frameTarget adapts the raster renderer + texture registry to
// runtime.FrameRenderer; Render captures the output image for encoding.
type frameTarget struct {
	r        *Renderer
	textures pixel.Registry
	target   *image.RGBA
	img      *image.RGBA
}

// Run drives a game through the offline raster target.
func Run(game runtime.Game, opts Options) error {
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}

	driver := runtime.NewDriver(game, log)
	cfg := driver.Config()

	// A texture that fails to decode is left nil in the registry (rendered as
	// the missing-texture placeholder) rather than aborting the whole run, so
	// one corrupt asset never blocks the others.
	textures, err := pixel.BuildRegistry(cfg.Assets)
	if err != nil {
		log.Error("build texture registry", "error", err)
	}

	fonts, err := typeface.BuildRegistry(cfg.Assets)
	if err != nil {
		log.Error("build font registry", "error", err)
	}

	cam := cfg.Camera
	cam.Viewport = math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: float64(opts.Width), Y: float64(opts.Height)})

	r := Renderer{
		Width:    opts.Width,
		Height:   opts.Height,
		Camera:   cam,
		Clear:    cfg.Clear,
		Textures: textures,
		Fonts:    fonts,
		Assets:   cfg.Assets,
		log:      log,

		GlyphOutlines: opts.GlyphOutlines,
	}

	target := frameTarget{r: &r, target: r.NewTarget(), textures: textures}
	if opts.Settle > 0 {
		step := opts.FrameDT
		if step <= 0 {
			step = 1.0 / 60
		}
		dur := time.Duration(step * float64(time.Second))
		for t := 0.0; t < opts.Settle; t += step {
			// The frame is rendered and thrown away, not just stepped: an
			// emitter is driven by its draw command and never advances on a
			// tick it was not drawn on, so a settle that only advanced time
			// would arrive at the right moment with an empty particle system.
			driver.RenderFrame(dur, &target)
			driver.AdvanceTime(dur)
		}
	}
	if opts.PNG != "" {
		driver.RenderFrame(0, &target)
		img := target.img
		if err := writeFile(opts.PNG, func(f *os.File) error {
			return png.Encode(f, img)
		}); err != nil {
			return err
		}
	}

	if (opts.GIF != "" || opts.FramesDir != "") && opts.Frames > 0 {
		delay := max(int(math.Round(opts.FrameDT*100)), 1)
		var anim *gif.GIF
		if opts.GIF != "" {
			anim = &gif.GIF{
				Image: make([]*image.Paletted, 0, opts.Frames),
				Delay: make([]int, 0, opts.Frames),
			}
		}
		frameDur := time.Duration(opts.FrameDT * float64(time.Second))
		for frame := range opts.Frames {
			driver.RenderFrame(frameDur, &target)
			img := target.img
			if opts.FramesDir != "" {
				if err := writeFramePNG(opts.FramesDir, frame, img); err != nil {
					return err
				}
			}
			if anim != nil {
				anim.Image = append(anim.Image, toPaletted(img))
				anim.Delay = append(anim.Delay, delay)
			}
			driver.AdvanceTime(time.Duration(opts.FrameDT * float64(time.Second)))
		}
		if anim != nil {
			if err := writeFile(opts.GIF, func(f *os.File) error {
				return gif.EncodeAll(f, anim)
			}); err != nil {
				return err
			}
		}
	}

	return nil
}

func (t *frameTarget) UpdateResources(updates runtime.FrameUpdates) {
	for _, u := range updates.Textures {
		if int(u.ID) < len(t.textures) && t.textures[u.ID] != nil && u.Image != nil {
			draw.Draw(t.textures[u.ID], t.textures[u.ID].Bounds(), u.Image, image.Point{}, draw.Src)
		}
	}
	// Textures first: retained batches may reference them.
	for _, u := range updates.SpriteBatches {
		if u.Op == runtime.BatchDelete {
			t.r.DeleteSpriteBatch(u.ID)
		} else {
			t.r.ReplaceSpriteBatch(u.ID, u.Instances)
		}
	}
	for _, u := range updates.TextBatches {
		if u.Op == runtime.BatchDelete {
			t.r.DeleteTextBatch(u.ID)
		} else {
			t.r.ReplaceTextBatch(u.ID, u.Labels)
		}
	}
}

func (t *frameTarget) Render(frame runtime.Frame) {
	// Offline raster owns the physical output viewport. Keep that established
	// sizing contract while taking the frame camera's render-time world/view.
	baseCamera := frame.Camera
	baseCamera.Viewport = t.r.Camera.Viewport
	t.r.RenderPassesInto(t.target, frame.Passes, render.Pass{
		Camera:   baseCamera,
		Commands: frame.Commands,
	})
	t.img = t.target
}

func writeFramePNG(dir string, frame int, img image.Image) error {
	path := filepath.Join(dir, fmt.Sprintf("frame-%04d.png", frame))
	return writeFile(path, func(f *os.File) error {
		return png.Encode(f, img)
	})
}

func writeFile(path string, fn func(*os.File) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	err = fn(f)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func toPaletted(img image.Image) *image.Paletted {
	bounds := img.Bounds()
	p := image.NewPaletted(bounds, palette.Plan9)
	draw.FloydSteinberg.Draw(p, bounds, img, image.Point{})
	return p
}
