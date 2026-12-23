package tess

import (
	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/render"
)

// Frame is the render-only input to Build: camera plus the painter-ordered
// commands of one camera pass. The core keeps this small type separate from
// runtime.Frame so it does not import the orchestration layer.
type Frame struct {
	Camera   render.Camera
	Commands []render.Command
	// Width and Height are the physical target dimensions. Zero uses the
	// dimensions supplied to Build or BuildPasses.
	Width, Height int
}

// BuiltPass contains the runs emitted for one camera pass. The builder's
// streams contain the concatenated payload of all built passes.
type BuiltPass struct {
	Camera render.Camera
	Runs   []StreamRun
	Width  int
	Height int
	start  int
	end    int
}

// StreamRun identifies one ordered draw in Builder's shared streams.
// ByteOffset is relative to the stream selected by Kind. VertexCount is a
// vertex count for mesh streams and a record count for DrawRunSprites and
// DrawRunText.
type StreamRun struct {
	Kind  DrawRunKind
	Blend render.Blend
	// Pass identifies the logical camera pass in a BuildPasses result.
	Pass int
	// Layer is the command layer shared by every draw merged into this run.
	// It selects the per-layer parallax camera and lets post-process passes
	// split the painter stream without rebuilding the vertex buffers.
	Layer       int
	Texture     render.TextureID
	AtlasKey    AtlasKey
	Particles   render.DrawParticles
	SpriteBatch render.DrawSpriteBatch
	TextBatch   render.DrawTextBatch
	ByteOffset  int
	VertexCount int
	// MeshStart and MeshCount select the objects of a DrawRunMesh.
	MeshStart, MeshCount int
}

// Builder tessellates frames into per-pipeline byte streams reused across
// frames. Build overwrites the previous frame's streams and returned runs.
type Builder struct {
	solid   []byte
	tex     []byte
	sprites []spriteRecord
	glyphs  []textGlyphRecord
	labels  []textLabelRecord
	meshes  []render.DrawMesh
	runs    []StreamRun
	passes  []BuiltPass

	slug          SlugText
	slugInstances []byte
	slugMissing   bool

	solidMesh Mesh
	texMesh   TexMesh

	// spriteArray selects the array-texture sprite path. It permits adjacent
	// DrawImage commands with different textures to share one draw run because
	// the texture layer is carried by each storage record.
	spriteArray bool
}

// SetSlugText sets the writer of the DrawText commands that DrawsSlug selects.
// Nil draws them with the glyph atlas.
func (b *Builder) SetSlugText(slug SlugText) { b.slug = slug }

// SlugInstanceStream returns the records of the DrawRunSlugText runs of the most
// recent Build. Each record occupies SlugInstanceStride bytes.
func (b *Builder) SlugInstanceStream() []byte { return b.slugInstances }

// SlugMissing reports if a DrawText asked for GlyphSlug when no writer was set.
// It stays true after the first such command.
func (b *Builder) SlugMissing() bool { return b.slugMissing }

// drawsSlug reports if cmd goes to the Slug stream instead of a glyph atlas.
func (b *Builder) drawsSlug(cam render.Camera, cmd render.DrawText) bool {
	if cmd.Strategy == render.GlyphSlug && b.slug == nil {
		b.slugMissing = true
	}
	return DrawsSlug(b.slug, cam, cmd)
}

// SetSpriteArray selects whether sprite records carry array-texture layers.
// Renderers enable it only when their declared textures fit one GPU texture
// array; the default preserves the individual-texture fallback.
func (b *Builder) SetSpriteArray(enabled bool) {
	b.spriteArray = enabled
}

// Meshes returns the objects of a DrawRunMesh. They stay valid until the next
// build.
func (b *Builder) Meshes(run StreamRun) []render.DrawMesh {
	return b.meshes[run.MeshStart : run.MeshStart+run.MeshCount]
}

// Build tessellates a frame into this builder's reusable streams.
func (b *Builder) Build(frame Frame, w, h int, provider AtlasProvider, sizes TexSizes) []StreamRun {
	b.reset()
	b.buildFrame(frame, w, h, provider, sizes)
	return b.runs
}

// BuildPasses tessellates several camera passes while keeping their command
// order separate. Vertex and instance offsets remain valid in the shared
// streams, so a host can submit all passes through one render pass.
func (b *Builder) BuildPasses(frames []Frame, w, h int, provider AtlasProvider, sizes TexSizes) []BuiltPass {
	b.reset()
	oldPasses := b.passes
	b.passes = b.passes[:0]
	for passIndex, frame := range frames {
		passW, passH := frame.Width, frame.Height
		if passW <= 0 || passH <= 0 {
			passW, passH = w, h
		}
		start := len(b.runs)
		b.buildFrame(frame, passW, passH, provider, sizes)
		for index := start; index < len(b.runs); index++ {
			b.runs[index].Pass = passIndex
		}
		b.passes = append(b.passes, BuiltPass{
			Camera: frame.Camera,
			Width:  passW,
			Height: passH,
			start:  start,
			end:    len(b.runs),
		})
	}
	for index := range b.passes {
		b.passes[index].Runs = b.runs[b.passes[index].start:b.passes[index].end]
	}
	if len(b.passes) < len(oldPasses) {
		clear(oldPasses[len(b.passes):])
	}
	return b.passes
}

// Runs returns the flattened runs produced by the most recent build.
func (b *Builder) Runs() []StreamRun { return b.runs }

func (b *Builder) reset() {
	b.solid = b.solid[:0]
	b.tex = b.tex[:0]
	b.sprites = b.sprites[:0]
	b.glyphs = b.glyphs[:0]
	b.labels = b.labels[:0]
	b.slugInstances = b.slugInstances[:0]
	b.meshes = b.meshes[:0]
	b.runs = b.runs[:0]
}

func (b *Builder) buildFrame(frame Frame, w, h int, provider AtlasProvider, sizes TexSizes) {
	buildCtx := ctx{cam: frame.Camera, w: float64(w), h: float64(h)}
	// The built-in Atlas is immutable and covers every rune it can render, so
	// it needs neither per-frame glyph discovery nor an AtlasKey map. Keeping
	// this path separate avoids doing a second, rune-by-rune pass over HUD
	// labels before emitting their instance records.
	var atlases map[AtlasKey]*Atlas
	ordered := true
	var fallback *Atlas
	if atlas, ok := provider.(*Atlas); ok {
		fallback = atlas
		for i := 1; i < len(frame.Commands); i++ {
			if frame.Commands[i].Layer() < frame.Commands[i-1].Layer() {
				ordered = false
				break
			}
		}
	} else {
		atlases, ordered = resolveFrameAtlases(frame.Commands, buildCtx, provider, b.drawsSlug)
	}
	sink := streamSink{
		builder:        b,
		ctx:            buildCtx,
		baseCam:        frame.Camera,
		atlases:        atlases,
		fallback:       fallback,
		sizes:          sizes,
		preserveLayers: hasPostChain(frame.Commands),
	}
	if ordered {
		render.EachOrdered(frame.Commands, &sink)
	} else {
		render.Each(frame.Commands, &sink)
	}
}

// Streams returns the mesh vertex data built by the most recent Build.
func (b *Builder) Streams() (solid, tex []byte) {
	return b.solid, b.tex
}

// SpriteStream returns the sprite storage records built by the most recent
// Build. Each record occupies SpriteStride bytes.
func (b *Builder) SpriteStream() []byte {
	return spriteBytes(b.sprites)
}

// TextGlyphStream returns the storage records built for DrawText commands.
// Each record occupies TextGlyphStride bytes.
func (b *Builder) TextGlyphStream() []byte {
	return textGlyphBytes(b.glyphs)
}

// TextLabelStream returns one shared transform/clip/tint record for every
// visible DrawText command in the most recent Build.
func (b *Builder) TextLabelStream() []byte {
	return textLabelBytes(b.labels)
}

type streamSink struct {
	builder  *Builder
	ctx      ctx
	baseCam  render.Camera
	atlases  map[AtlasKey]*Atlas
	fallback *Atlas
	sizes    TexSizes
	layer    int
	hasLayer bool

	lastRun        streamRunIdentity
	hasLast        bool
	preserveLayers bool

	// meshRun is the run that collects the meshes of meshLayer.
	meshRun, meshLayer int
	hasMeshRun         bool
}

func hasPostChain(commands []render.Command) bool {
	for _, command := range commands {
		if _, ok := command.(render.PostChain); ok {
			return true
		}
	}
	return false
}

type streamRunIdentity struct {
	kind    DrawRunKind
	layer   int
	blend   render.Blend
	texture render.TextureID
	atlas   AtlasKey
}

type frameAtlasRequest struct {
	key    AtlasKey
	cached *Atlas
	runes  []rune
	ascii  [128]bool
	other  map[rune]struct{}
}

func (r *frameAtlasRequest) add(text string) {
	if r.cached != nil && printableASCII(text) {
		return
	}
	for _, char := range text {
		if r.cached != nil && r.cached.covers(char) {
			continue
		}
		if char < 128 {
			if r.ascii[char] {
				continue
			}
			r.ascii[char] = true
		} else {
			if r.other == nil {
				r.other = make(map[rune]struct{})
			}
			if _, exists := r.other[char]; exists {
				continue
			}
			r.other[char] = struct{}{}
		}
		r.runes = append(r.runes, char)
	}
}

func resolveFrameAtlases(commands []render.Command, c ctx, provider AtlasProvider, skip func(render.Camera, render.DrawText) bool) (map[AtlasKey]*Atlas, bool) {
	ordered := true
	if provider == nil {
		return nil, false
	}
	var requests []frameAtlasRequest
	indices := make(map[AtlasKey]int)
	cache, hasCache := provider.(CachedAtlasProvider)
	for commandIndex, command := range commands {
		if commandIndex > 0 && command.Layer() < commands[commandIndex-1].Layer() {
			ordered = false
		}
		cmd, ok := command.(render.DrawText)
		if !ok || cmd.Text == "" || cmd.Color.A <= 0 || skip(c.cam, cmd) {
			continue
		}
		size := cmd.Size
		if size <= 0 {
			size = glyphHeight
		}
		px := textPixelSize(c, size)
		if px <= 0 {
			continue
		}
		key := AtlasKey{Font: cmd.Font, PX: px}
		requestIndex, exists := indices[key]
		if !exists {
			requestIndex = len(requests)
			indices[key] = requestIndex
			request := frameAtlasRequest{key: key}
			if hasCache {
				request.cached, _ = cache.CachedAtlas(key.Font, key.PX)
			}
			requests = append(requests, request)
		}
		requests[requestIndex].add(cmd.Text)
	}
	if len(requests) == 0 {
		return nil, ordered
	}

	resolved := make(map[AtlasKey]*Atlas, len(requests))
	var builtin *Atlas
	for requestIndex := range requests {
		request := &requests[requestIndex]
		if request.cached != nil && len(request.runes) == 0 {
			resolved[request.key] = request.cached
			continue
		}
		text := string(request.runes)
		atlas, err := provider.AtlasFor(request.key.Font, request.key.PX, text)
		if err != nil || atlas == nil {
			if builtin == nil {
				builtin, _ = provider.AtlasFor(0, glyphHeight, text)
				if builtin == nil {
					builtin = NewAtlas()
				}
			}
			atlas = builtin
		}
		resolved[request.key] = atlas
	}
	return resolved, ordered
}

// appendRun is the only place that decides whether adjacent stream content
// can share a draw. Its narrow parameters avoid copying StreamRun's particle
// payload for every ordinary mesh, sprite, or text command.
func (s *streamSink) appendRun(kind DrawRunKind, blend render.Blend, texture render.TextureID, atlas AtlasKey, byteOffset, vertexCount int) {
	identity := streamRunIdentity{kind: kind, layer: s.runLayer(), blend: blend, texture: texture, atlas: atlas}
	if s.hasLast && s.lastRun == identity {
		s.builder.runs[len(s.builder.runs)-1].VertexCount += vertexCount
		return
	}
	s.startRun(identity, texture, atlas, byteOffset, vertexCount)
}

// runLayer collapses every run onto layer zero when nothing downstream needs
// the split: parallax selects a camera per layer, a post chain cuts the
// stream between passes. Collapsing keeps painter-order merging effective.
func (s *streamSink) runLayer() int {
	if len(s.baseCam.Parallax) == 0 && !s.preserveLayers {
		return 0
	}
	return s.layer
}

// startRun keeps the allocation-heavy cold path out of appendRun's merge
// path, which executes once per command in large sprite and text streams.
func (s *streamSink) startRun(identity streamRunIdentity, texture render.TextureID, atlas AtlasKey, byteOffset, vertexCount int) {
	s.builder.runs = append(s.builder.runs, StreamRun{
		Kind: identity.kind, Blend: identity.blend, Layer: identity.layer, Texture: texture, AtlasKey: atlas,
		ByteOffset: byteOffset, VertexCount: vertexCount,
	})
	s.lastRun = identity
	s.hasLast = true
}

// prepare is the only place a visitor reads a command's layer: it records
// the layer for runLayer and swaps in that layer's parallax camera.
func (s *streamSink) prepare(command render.Command) {
	layer := command.Layer()
	if s.hasLayer && s.layer == layer {
		return
	}
	s.layer = layer
	s.hasLayer = true
	s.ctx.cam = s.baseCam.ForLayer(layer)
}

func (s *streamSink) solidBegin(clip math2d.Rect) int {
	s.builder.solidMesh.reset(&s.builder.solid, clip.Width() > 0 && clip.Height() > 0)
	return len(s.builder.solid)
}

func (s *streamSink) solidEnd(start int, blend render.Blend) {
	s.builder.solidMesh.flush()
	count := (len(s.builder.solid) - start) / SolidVertexStride
	if count > 0 {
		s.appendRun(DrawRunSolid, blend, 0, AtlasKey{}, start, count)
	}
}

func (s *streamSink) texBegin(clip math2d.Rect) int {
	s.builder.texMesh.reset(&s.builder.tex, clip.Width() > 0 && clip.Height() > 0)
	return len(s.builder.tex)
}

func (s *streamSink) texEnd(texture render.TextureID, start int, blend render.Blend) {
	s.builder.texMesh.flush()
	count := (len(s.builder.tex) - start) / TexVertexStride
	if count > 0 {
		s.appendRun(DrawRunTextured, blend, texture, AtlasKey{}, start, count)
	}
}

func (s *streamSink) VisitRect(cmd render.DrawRect) {
	s.prepare(cmd)
	start := s.solidBegin(cmd.Clip)
	AppendRect(&s.builder.solidMesh, s.ctx, cmd)
	s.solidEnd(start, cmd.BlendMode)
}

func (s *streamSink) VisitCircle(cmd render.DrawCircle) {
	s.prepare(cmd)
	start := s.solidBegin(cmd.Clip)
	AppendCircle(&s.builder.solidMesh, s.ctx, cmd)
	s.solidEnd(start, cmd.BlendMode)
}

func (s *streamSink) VisitEllipse(cmd render.DrawEllipse) {
	s.prepare(cmd)
	start := s.solidBegin(cmd.Clip)
	AppendEllipse(&s.builder.solidMesh, s.ctx, cmd)
	s.solidEnd(start, cmd.BlendMode)
}

func (s *streamSink) VisitPoint(cmd render.DrawPoint) {
	s.prepare(cmd)
	start := s.solidBegin(cmd.Clip)
	AppendPoint(&s.builder.solidMesh, s.ctx, cmd)
	s.solidEnd(start, cmd.BlendMode)
}

func (s *streamSink) VisitLine(cmd render.DrawLine) {
	s.prepare(cmd)
	start := s.solidBegin(cmd.Clip)
	AppendLine(&s.builder.solidMesh, s.ctx, cmd)
	s.solidEnd(start, cmd.BlendMode)
}

func (s *streamSink) VisitArc(cmd render.DrawArc) {
	s.prepare(cmd)
	start := s.solidBegin(cmd.Clip)
	AppendArc(&s.builder.solidMesh, s.ctx, cmd)
	s.solidEnd(start, cmd.BlendMode)
}

func (s *streamSink) VisitPolygon(cmd render.DrawPolygon) {
	s.prepare(cmd)
	start := s.solidBegin(cmd.Clip)
	AppendPolygon(&s.builder.solidMesh, s.ctx, cmd)
	s.solidEnd(start, cmd.BlendMode)
}

func (s *streamSink) VisitTriangles(cmd render.DrawTriangles) {
	s.prepare(cmd)
	start := s.solidBegin(cmd.Clip)
	AppendTriangles(&s.builder.solidMesh, s.ctx, cmd)
	s.solidEnd(start, cmd.BlendMode)
}

func (s *streamSink) VisitParticles(cmd render.DrawParticles) {
	s.prepare(cmd)
	s.builder.runs = append(s.builder.runs, StreamRun{Kind: DrawRunParticles, Layer: s.runLayer(), Particles: cmd})
	s.hasLast = false
}

func (s *streamSink) VisitSpriteBatch(cmd render.DrawSpriteBatch) {
	s.prepare(cmd)
	// A retained batch owns GPU state and breaks painter-order merging, like
	// a particle command: one command per run, no instance payload.
	s.builder.runs = append(s.builder.runs, StreamRun{Kind: DrawRunSpriteBatch, Layer: s.runLayer(), SpriteBatch: cmd})
	s.hasLast = false
}

func (s *streamSink) VisitTextBatch(cmd render.DrawTextBatch) {
	s.prepare(cmd)
	// A retained text batch owns GPU state and breaks painter-order merging,
	// like a particle/sprite-batch command: one command per run, no payload.
	s.builder.runs = append(s.builder.runs, StreamRun{Kind: DrawRunTextBatch, Layer: s.runLayer(), TextBatch: cmd})
	s.hasLast = false
}

// VisitMesh adds the object to the run of its layer. The first mesh of the layer
// places the run. Later 2D commands therefore cover the whole group, and the
// depth test works between all the meshes of the layer.
func (s *streamSink) VisitMesh(cmd render.DrawMesh) {
	s.prepare(cmd)
	if !s.hasMeshRun || s.meshLayer != cmd.LayerValue {
		s.meshRun, s.meshLayer, s.hasMeshRun = len(s.builder.runs), cmd.LayerValue, true
		s.builder.runs = append(s.builder.runs, StreamRun{
			Kind: DrawRunMesh, Layer: s.runLayer(), MeshStart: len(s.builder.meshes),
		})
		s.hasLast = false
	}
	s.builder.meshes = append(s.builder.meshes, cmd)
	s.builder.runs[s.meshRun].MeshCount++
}

// VisitPostChain is handled by the host renderer outside tessellation. The
// command must still be accepted by this sink so the dispatch contract stays
// exhaustive while the host extracts the chain from the frame.
func (s *streamSink) VisitPostChain(render.PostChain) {}

func (s *streamSink) VisitText(cmd render.DrawText) {
	s.prepare(cmd)
	if s.builder.drawsSlug(s.ctx.cam, cmd) {
		start := len(s.builder.slugInstances)
		clipMin, clipMax := textClip(s.ctx, cmd)
		s.builder.slugInstances, _ = s.builder.slug.AppendInstances(s.builder.slugInstances, cmd, s.ctx.cam, clipMin, clipMax)
		if count := (len(s.builder.slugInstances) - start) / SlugInstanceStride; count > 0 {
			s.appendRun(DrawRunSlugText, cmd.BlendMode, 0, AtlasKey{}, start, count)
		}
		return
	}
	size := cmd.Size
	if size <= 0 {
		size = glyphHeight
	}
	px := textPixelSize(s.ctx, size)
	if px <= 0 {
		return
	}
	atlas := s.fallback
	if atlas == nil {
		atlas = s.atlases[AtlasKey{Font: cmd.Font, PX: px}]
	}
	if atlas == nil {
		return
	}
	start := len(s.builder.glyphs) * TextGlyphStride
	count := appendTextGlyphRecords(&s.builder.glyphs, &s.builder.labels, s.ctx, cmd, atlas)
	if count == 0 {
		return
	}
	s.appendRun(DrawRunText, cmd.BlendMode, 0, atlas.Key, start, count)
}

func (s *streamSink) VisitImage(cmd render.DrawImage) {
	s.prepare(cmd)
	texW, texH, ok := s.sizes.Lookup(cmd.Texture)
	if !ok {
		if corners, ok := imageScreenCorners(s.ctx, cmd); ok {
			start := s.solidBegin(cmd.Clip)
			appendMissingTexture(&s.builder.solidMesh, s.ctx, corners, cmd.Clip)
			s.solidEnd(start, cmd.BlendMode)
		}
		return
	}
	if s.ctx.perVertex(cmd.Transform) {
		// A transformed sprite leaves the instanced fast path (whose record
		// carries no per-sprite matrix) and draws as an explicit textured quad,
		// so rotation/shear/scale are honored like the raster backend. A
		// skewing camera is the same situation arriving from the other side:
		// the record holds a centre and half-extents, which describe an
		// upright rectangle and nothing else.
		start := s.texBegin(cmd.Clip)
		AppendImage(&s.builder.texMesh, s.ctx, cmd, texW, texH)
		s.texEnd(cmd.Texture, start, cmd.BlendMode)
		return
	}
	start := len(s.builder.sprites) * SpriteStride
	if !appendSpriteRecord(&s.builder.sprites, s.ctx, cmd, texW, texH, uint32(cmd.Texture-1)) {
		return
	}
	runTexture := cmd.Texture
	if s.builder.spriteArray {
		runTexture = 0
	}
	s.appendRun(DrawRunSprites, cmd.BlendMode, runTexture, AtlasKey{}, start, 1)
}

func (s *streamSink) VisitImageQuad(cmd render.DrawImageQuad) {
	s.prepare(cmd)
	screen, _, valid := imageQuadProjection(s.ctx, transformedCorners(cmd.Transform, cmd.Corners))
	if !valid {
		return
	}
	texW, texH, ok := s.sizes.Lookup(cmd.Texture)
	if !ok {
		start := s.solidBegin(cmd.Clip)
		appendMissingTexture(&s.builder.solidMesh, s.ctx, screen, cmd.Clip)
		s.solidEnd(start, cmd.BlendMode)
		return
	}
	start := s.texBegin(cmd.Clip)
	AppendImageQuad(&s.builder.texMesh, s.ctx, cmd, texW, texH)
	s.texEnd(cmd.Texture, start, cmd.BlendMode)
}
