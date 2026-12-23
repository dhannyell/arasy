package tess

import (
	internalrender "github.com/dhannyell/arasy/internal/render"
	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/render"
)

// Vertex is one interleaved vertex: clip-space position and straight-alpha
// color, matching the WGSL vertex layout (float32x2 + float32x4).
type Vertex struct {
	X, Y       float32
	R, G, B, A float32
}

// Mesh accumulates triangles for the solid-color pipeline.
type Mesh struct {
	Vertices    []Vertex
	strokeJoins [][2]math2d.Vec2
	stream      *[]byte
	collect     bool
}

func (m *Mesh) reset(stream *[]byte, collect bool) {
	m.Vertices = m.Vertices[:0]
	m.stream = stream
	m.collect = collect
}

func (m *Mesh) append(vertices ...Vertex) {
	if m.stream != nil && !m.collect {
		for _, v := range vertices {
			*m.stream = appendSolidVertex(*m.stream, v)
		}
		return
	}
	m.Vertices = append(m.Vertices, vertices...)
}

func (m *Mesh) flush() {
	if m.stream == nil {
		return
	}
	for _, v := range m.Vertices {
		*m.stream = appendSolidVertex(*m.stream, v)
	}
	m.Vertices = m.Vertices[:0]
}

type ctx struct {
	cam  render.Camera
	w, h float64
}

// perVertex reports whether a shape has to be walked in world space rather
// than rebuilt on screen from a centre and a pair of radii.
//
// A command transform is the familiar reason. A skewing camera is the other:
// Camera.View turns a square into a parallelogram and a circle into a slanted
// ellipse, and no pair of screen corners describes either. Both backends that
// share this package get the answer from here, so neither can drift from the
// raster reference on its own.
func (c ctx) perVertex(transform math2d.Affine) bool {
	return !transform.IsIdentity() || c.cam.Skews()
}

func vertex(pos [2]float32, col render.Color) Vertex {
	return Vertex{
		X: pos[0],
		Y: pos[1],
		R: float32(col.R),
		G: float32(col.G),
		B: float32(col.B),
		A: float32(col.A),
	}
}

func pushTri(m *Mesh, a, b, c [2]float32, col render.Color) {
	m.append(
		vertex(a, col),
		vertex(b, col),
		vertex(c, col),
	)
}

func pushQuad(m *Mesh, a, b, c, d [2]float32, col render.Color) {
	pushTri(m, a, b, c, col)
	pushTri(m, a, c, d, col)
}

// DrawRunKind identifies the WebGPU pipeline needed for one ordered run.
type DrawRunKind uint8

const (
	DrawRunSolid DrawRunKind = iota
	DrawRunTextured
	DrawRunSprites
	DrawRunText
	DrawRunParticles
	// DrawRunSpriteBatch draws one retained sprite batch. The run carries the
	// command (batch ID and animation uniforms) but no instance payload:
	// content lives in the backend's retained registry.
	DrawRunSpriteBatch
	// DrawRunTextBatch draws one retained text batch. The run carries the
	// command (batch ID) but no glyph/label payload: content lives in the
	// backend's retained text registry.
	DrawRunTextBatch
	// DrawRunSlugText draws Slug glyph layers. VertexCount counts the records of
	// Builder.SlugInstanceStream, as ByteOffset does in bytes.
	DrawRunSlugText
	// DrawRunMesh draws every DrawMesh of one layer. Builder.Meshes returns
	// them.
	DrawRunMesh
)

// SlugInstanceStride is the size in bytes of one record of SlugText.
const SlugInstanceStride = 64

// SlugText writes DrawText commands as Slug records. It is an interface so that
// only a host that sets it pays for the outline code in its binary.
type SlugText interface {
	// Has reports if the implementation can draw text in the font.
	Has(render.FontID) bool
	// AppendInstances appends the records of cmd and returns the screen bounds of
	// the new glyphs. clipMin and clipMax are in screen pixels.
	AppendInstances(dst []byte, cmd render.DrawText, cam render.Camera, clipMin, clipMax math2d.Vec2) ([]byte, math2d.Rect)
}

// appendMissingTexture emits the shared diagnostic pattern from screen-space corners
// (TL, TR, BR, BL), in place of a DrawImage or DrawImageQuad command whose
// texture id could not be resolved through TexSizes.
func appendMissingTexture(m *Mesh, c ctx, corners [4]math2d.Vec2, clip math2d.Rect) {
	start := len(m.Vertices)
	pushScreenQuad(m, c,
		corners[0].X, corners[0].Y,
		corners[1].X, corners[1].Y,
		corners[2].X, corners[2].Y,
		corners[3].X, corners[3].Y,
		internalrender.MissingTextureBackground(),
	)

	lines, width := internalrender.MissingTextureMark(corners)
	for _, line := range lines {
		appendLineQuad(m, c, line[0], line[1], width, internalrender.MissingTextureMarkColor())
	}

	if clip.Width() > 0 && clip.Height() > 0 {
		clipped := clipTriangles(m.Vertices[start:], clipRect(c, clip))
		m.Vertices = append(m.Vertices[:start], clipped...)
	}
}
