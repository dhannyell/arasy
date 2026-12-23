package raster

import (
	"fmt"
	"image"
	"image/draw"
	"log/slog"
	"math"

	"github.com/dhannyell/arasy/asset"
	"github.com/dhannyell/arasy/asset/pixel"
	"github.com/dhannyell/arasy/asset/typeface"
	"github.com/dhannyell/arasy/internal/diagnostic"
	"github.com/dhannyell/arasy/internal/render/frameplan"
	"github.com/dhannyell/arasy/internal/render/slugcore"
	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/particle"
	"github.com/dhannyell/arasy/render"
	"golang.org/x/image/font"
)

// Renderer draws backend-agnostic render commands into an RGBA image.
type Renderer struct {
	Width, Height int
	Camera        render.Camera
	Clear         render.Color

	// Textures resolves TextureIDs to decoded pixels. Nil is valid:
	// every DrawImage then renders the missing-texture placeholder.
	Textures pixel.Registry
	Fonts    typeface.Registry
	Assets   asset.Manifest
	// GlyphOutlines enables text from glyph outlines, for render.GlyphSlug and
	// render.GlyphAuto. Set it to slug.Outlines. If it is nil, all text uses the
	// glyph atlas.
	GlyphOutlines slugcore.Factory

	// faceCache memoizes opentype faces per font and pixel size. Lazily
	// initialized; the Renderer is used from a single goroutine (offline
	// Run and tests), so no locking.
	faceCache map[faceKey]font.Face

	// slug draws GlyphSlug text. Lazily initialized.
	slug       slugcore.Engine
	slugGlyphs []slugcore.Glyph

	particles   *particle.EmitterSet
	diagnostics diagnostic.Once
	log         *slog.Logger
	planner     frameplan.Planner

	// spriteBatches/textBatches hold retained batch content published through
	// Replace*Batch. Render-only: never snapshotted or recorded.
	spriteBatches map[render.SpriteBatchID][]render.SpriteInstance
	textBatches   map[render.TextBatchID][]render.TextLabel

	// additiveScratch is the transparent layer additive commands draw into
	// before being summed onto the frame. Lazily sized, reused across
	// commands and frames.
	additiveScratch *image.RGBA

	// postScratch keeps post-effect buffers alive across frames.
	postScratch *postScratch
	viewport    image.Rectangle
	viewportSet bool
}

// drawAdditive renders one command into a transparent scratch image and sums
// the result into dst channel-wise — the same light-accumulating operator the
// GPU backends select as an additive pipeline.
func (r *Renderer) drawAdditive(dst *image.RGBA, draw func(*image.RGBA)) {
	if r.additiveScratch == nil || r.additiveScratch.Bounds() != dst.Bounds() {
		r.additiveScratch = image.NewRGBA(dst.Bounds())
	} else {
		clear(r.additiveScratch.Pix)
	}
	draw(r.additiveScratch)
	addImage(dst, r.additiveScratch)
}

func addImage(dst, src *image.RGBA) {
	for i := 0; i < len(src.Pix); i += 4 {
		if src.Pix[i] == 0 && src.Pix[i+1] == 0 && src.Pix[i+2] == 0 && src.Pix[i+3] == 0 {
			continue
		}
		for j := i; j < i+4; j++ {
			dst.Pix[j] = saturatingAdd(dst.Pix[j], src.Pix[j])
		}
	}
}

// NewTarget allocates an RGBA image sized for this renderer.
func (r *Renderer) NewTarget() *image.RGBA {
	return image.NewRGBA(image.Rect(0, 0, r.Width, r.Height))
}

// Render draws commands into a new RGBA image.
func (r *Renderer) Render(commands []render.Command) *image.RGBA {
	img := r.NewTarget()
	r.RenderInto(img, commands)
	return img
}

// RenderInto draws commands into dst, which must match this renderer's
// dimensions. The image is cleared with r.Clear before drawing.
func (r *Renderer) RenderInto(dst *image.RGBA, commands []render.Command) {
	r.RenderPassesInto(dst, nil, render.Pass{Camera: r.Camera, Commands: commands})
}

// RenderPassesInto clears dst once, draws extra passes in declaration order,
// and draws the base pass last. Each pass uses its own camera and is clipped
// to that camera's viewport.
func (r *Renderer) RenderPassesInto(dst *image.RGBA, passes []render.Pass, base render.Pass) {
	if dst == nil {
		panic("raster: RenderInto target is nil")
	}

	wantBounds := image.Rect(0, 0, r.Width, r.Height)
	if dst.Bounds() != wantBounds {
		panic(fmt.Sprintf("raster: RenderInto target bounds = %v, want %v", dst.Bounds(), wantBounds))
	}

	fillRect(dst, dst.Bounds(), toRGBA(r.Clear))
	if r.particles != nil {
		r.particles.BeginFrame()
	}

	originalCamera := r.Camera
	originalViewport := r.viewport
	originalViewportSet := r.viewportSet
	defer func() {
		r.Camera = originalCamera
		r.viewport = originalViewport
		r.viewportSet = originalViewportSet
		if r.slug != nil {
			r.slug.EndFrame()
		}
	}()

	planned, diagnostics := r.planner.Plan(frameplan.Input{
		Camera: base.Camera, Commands: base.Commands, Passes: passes,
		SurfaceW: r.Width, SurfaceH: r.Height,
		Targets: func(id render.TextureID) (frameplan.TargetInfo, bool) {
			decl, ok := r.Assets.TextureDecl(id)
			return frameplan.TargetInfo{W: decl.W, H: decl.H, Dynamic: decl.Dynamic}, ok
		},
	})
	for _, diag := range diagnostics {
		r.logPassDiagnostic(diag)
	}
	for _, pass := range planned {
		if pass.Target != 0 {
			target, ok := r.passTarget(pass.Target)
			if !ok {
				continue
			}
			clear(target.Pix)
			r.renderPass(target, pass)
			continue
		}
		r.renderPass(dst, pass)
	}
}

// passTarget resolves the CPU storage of a dynamic texture that a pass may
// overwrite. Static and unknown textures stay source-only by contract.
func (r *Renderer) passTarget(id render.TextureID) (*image.RGBA, bool) {
	target := r.Textures.Lookup(id)
	if target == nil {
		r.diagnostics.Log(r.log, slog.LevelWarn,
			diagnostic.Key{Code: frameplan.CodeTargetUnavailable, ID: uint64(id)},
			"raster: pass target has no pixel storage; pass skipped", "target", id)
		return nil, false
	}
	return target, true
}

func (r *Renderer) renderPass(dst *image.RGBA, pass frameplan.Pass) {
	r.Camera = pass.Camera
	r.viewport = viewportBounds(pass.Camera.Viewport, dst.Bounds())
	r.viewportSet = true

	if pass.Base && pass.HasPost {
		r.renderPostChain(dst, pass.Commands, pass.Post, pass.Preserve)
		return
	}
	r.renderCommands(dst, pass.Commands)
}

func viewportBounds(viewport math2d.Rect, bounds image.Rectangle) image.Rectangle {
	return image.Rect(
		int(math.Floor(viewport.Min.X)),
		int(math.Floor(viewport.Min.Y)),
		int(math.Ceil(viewport.Max.X)),
		int(math.Ceil(viewport.Max.Y)),
	).Intersect(bounds)
}

// renderCommands is the single dispatch point into the sink: it attaches
// per-layer parallax camera state when the camera declares parallax and
// restores the base camera afterwards.
func (r *Renderer) renderCommands(dst *image.RGBA, commands []render.Command) {
	sink := rasterSink{renderer: r, image: dst}
	if len(r.Camera.Parallax) == 0 {
		render.Each(commands, sink)
		return
	}

	baseCamera := r.Camera
	defer func() { r.Camera = baseCamera }()

	sink.layers = &rasterLayerState{renderer: r, base: baseCamera}
	render.Each(commands, sink)
}

func (r *Renderer) renderPostChain(dst *image.RGBA, commands []render.Command, chain render.PostChain, preserve bool) {
	below, above := frameplan.PostPartitions(commands, chain.BelowLayer)
	if r.postScratch == nil {
		r.postScratch = &postScratch{}
	}
	// The clear fill overwrites every pixel, so the frame-to-frame reuse of
	// the scene image cannot leak previous content.
	r.postScratch.scene = ensureImage(r.postScratch.scene, dst.Bounds())
	scene := r.postScratch.scene
	fillRect(scene, scene.Bounds(), toRGBA(r.Clear))
	if preserve {
		draw.Draw(scene, scene.Bounds(), dst, dst.Bounds().Min, draw.Src)
	}
	r.renderCommands(scene, below)
	applyPostChain(scene, chain, r.Camera, r.postScratch)
	draw.Draw(dst, dst.Bounds(), scene, scene.Bounds().Min, draw.Src)
	r.renderCommands(dst, above)
}

func (r *Renderer) logPassDiagnostic(diag frameplan.Diagnostic) {
	r.diagnostics.Log(r.log, slog.LevelWarn,
		diagnostic.Key{Code: diag.Code, ID: uint64(diag.Target)},
		"raster: "+diag.Message(), "target", diag.Target)
}

type rasterSink struct {
	renderer *Renderer
	image    *image.RGBA
	layers   *rasterLayerState
}

type rasterLayerState struct {
	renderer    *Renderer
	base        render.Camera
	active      int
	initialized bool
}

func (s *rasterLayerState) use(layer int) {
	if s.initialized && s.active == layer {
		return
	}
	s.renderer.Camera = s.base.ForLayer(layer)
	s.active = layer
	s.initialized = true
}

func (s rasterSink) prepareLayer(layer int) {
	if s.layers != nil {
		s.layers.use(layer)
	}
}

// compose routes a command to the frame directly or, when the command asks
// for additive blending, through the scratch layer that turns the
// source-over rasterizers into a light-accumulating draw.
func (s rasterSink) compose(mode render.Blend, draw func(*image.RGBA)) {
	if mode == render.BlendAdditive {
		s.renderer.drawAdditive(s.image, draw)
		return
	}
	draw(s.image)
}

func (s rasterSink) VisitRect(command render.DrawRect) {
	s.prepareLayer(command.Layer())
	s.compose(command.BlendMode, func(img *image.RGBA) { s.renderer.drawRect(img, command) })
}

func (s rasterSink) VisitCircle(command render.DrawCircle) {
	s.prepareLayer(command.Layer())
	s.compose(command.BlendMode, func(img *image.RGBA) { s.renderer.drawCircle(img, command) })
}

func (s rasterSink) VisitEllipse(command render.DrawEllipse) {
	s.prepareLayer(command.Layer())
	s.compose(command.BlendMode, func(img *image.RGBA) { s.renderer.drawEllipse(img, command) })
}

func (s rasterSink) VisitPoint(command render.DrawPoint) {
	s.prepareLayer(command.Layer())
	s.compose(command.BlendMode, func(img *image.RGBA) { s.renderer.drawPoint(img, command) })
}

func (s rasterSink) VisitLine(command render.DrawLine) {
	s.prepareLayer(command.Layer())
	s.compose(command.BlendMode, func(img *image.RGBA) { s.renderer.drawLine(img, command) })
}

func (s rasterSink) VisitText(command render.DrawText) {
	s.prepareLayer(command.Layer())
	s.compose(command.BlendMode, func(img *image.RGBA) { s.renderer.drawText(img, command) })
}

func (s rasterSink) VisitArc(command render.DrawArc) {
	s.prepareLayer(command.Layer())
	s.compose(command.BlendMode, func(img *image.RGBA) { s.renderer.drawArc(img, command) })
}

func (s rasterSink) VisitPolygon(command render.DrawPolygon) {
	s.prepareLayer(command.Layer())
	s.compose(command.BlendMode, func(img *image.RGBA) { s.renderer.drawPolygon(img, command) })
}

func (s rasterSink) VisitTriangles(command render.DrawTriangles) {
	s.prepareLayer(command.Layer())
	s.compose(command.BlendMode, func(img *image.RGBA) { s.renderer.drawTriangles(img, command) })
}

func (s rasterSink) VisitImage(command render.DrawImage) {
	s.prepareLayer(command.Layer())
	s.compose(command.BlendMode, func(img *image.RGBA) { s.renderer.drawImage(img, command) })
}

func (s rasterSink) VisitImageQuad(command render.DrawImageQuad) {
	s.prepareLayer(command.Layer())
	s.compose(command.BlendMode, func(img *image.RGBA) { s.renderer.drawImageQuad(img, command) })
}

func (s rasterSink) VisitParticles(command render.DrawParticles) {
	s.prepareLayer(command.Layer())
	s.renderer.drawParticles(s.image, command)
}

func (s rasterSink) VisitSpriteBatch(command render.DrawSpriteBatch) {
	s.prepareLayer(command.Layer())
	s.renderer.drawSpriteBatch(s.image, command)
}

func (s rasterSink) VisitTextBatch(command render.DrawTextBatch) {
	s.prepareLayer(command.Layer())
	s.renderer.drawTextBatch(s.image, command)
}

// VisitMesh warns instead of drawing: this renderer has no 3D path.
func (s rasterSink) VisitMesh(render.DrawMesh) {
	s.renderer.diagnostics.Log(s.renderer.log, slog.LevelWarn,
		diagnostic.Key{Code: "mesh-unsupported"},
		"raster: DrawMesh needs a GPU renderer; command skipped")
}

// VisitPostChain is handled by renderPostChain outside the ordinary command
// sink pass.
func (s rasterSink) VisitPostChain(render.PostChain) {}
