package mesh3d

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/math3d"
	"github.com/dhannyell/arasy/render"
)

func floats(data []byte) []float64 {
	out := make([]float64, len(data)/4)
	for i := range out {
		out[i] = float64(math.Float32frombits(binary.LittleEndian.Uint32(data[4*i:])))
	}
	return out
}

func near(a, b, tolerance float64) bool { return math.Abs(a-b) <= tolerance }

// The GPU must put a point where Camera3D.ProjectPoint says it is, because
// games use ProjectPoint to place 2D labels over 3D objects.
func TestSceneMatrixMatchesProjectPoint(t *testing.T) {
	const width, height = 800.0, 600.0
	camera := render.Camera3D{
		Eye: math3d.Vec3{X: 1004, Y: -7, Z: 3}, Target: math3d.Vec3{X: 1000, Z: 1}, FOV: 0.9, Near: 0.1,
	}
	areas := map[string]math2d.Rect{
		"full surface": math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: width, Y: height}),
		"part":         math2d.NewRect(math2d.Vec2{X: 100, Y: 30}, math2d.Vec2{X: 300, Y: 400}),
	}
	for name, area := range areas {
		t.Run(name, func(t *testing.T) {
			data, ok := AppendScene(nil, camera, render.Lighting3D{}, area, width, height)
			if !ok || len(data) != SceneSize {
				t.Fatalf("scene = %d bytes, ok %v; want %d bytes", len(data), ok, SceneSize)
			}
			m := floats(data)[:16]
			for _, point := range []math3d.Vec3{{X: 1000, Z: 1}, {X: 1001.5, Y: 2, Z: -1}, {X: 998, Y: 9, Z: 4}} {
				p := point.Sub(camera.Eye)
				clip := func(row int) float64 { return m[row]*p.X + m[4+row]*p.Y + m[8+row]*p.Z + m[12+row] }
				w := clip(3)
				got := math2d.Vec2{X: (clip(0)/w + 1) / 2 * width, Y: (1 - clip(1)/w) / 2 * height}
				want, distance, visible := camera.ProjectPoint(point, area)
				if !visible || !near(got.X, want.X, 1e-2) || !near(got.Y, want.Y, 1e-2) {
					t.Errorf("point %v: pixel = %v, want %v", point, got, want)
				}
				if depth := clip(2) / w; !near(depth, camera.Near/distance, 1e-6) {
					t.Errorf("point %v: depth = %v, want near/distance = %v", point, depth, camera.Near/distance)
				}
			}
		})
	}
}

func TestSceneRejectsCameraWithoutView(t *testing.T) {
	area := math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 10, Y: 10})
	good := render.Camera3D{Eye: math3d.Vec3{X: 1}, FOV: 1, Near: 0.1}
	noFOV, noNear, noDirection := good, good, good
	noFOV.FOV, noNear.Near, noDirection.Target = 0, 0, good.Eye
	for name, camera := range map[string]render.Camera3D{"zero": {}, "FOV": noFOV, "Near": noNear, "direction": noDirection} {
		if _, ok := AppendScene(nil, camera, render.Lighting3D{}, area, 10, 10); ok {
			t.Errorf("camera with invalid %s was accepted", name)
		}
	}
}

// The renderer hides back faces, so a wrong triangle order would make a side
// of the mesh disappear.
func TestLibraryMeshesFaceOutAndMeasureOneUnit(t *testing.T) {
	library := NewLibrary()
	vertices := floats(library.Vertices)
	vertex := func(i int) (position, normal math3d.Vec3) {
		index := int(binary.LittleEndian.Uint16(library.Indices[2*i:]))
		v := vertices[6*index:]
		return math3d.Vec3{X: v[0], Y: v[1], Z: v[2]}, math3d.Vec3{X: v[3], Y: v[4], Z: v[5]}
	}
	for name, mesh := range map[string]render.MeshID{"box": render.MeshBox, "sphere": render.MeshSphere} {
		shape, ok := library.Shape(mesh)
		if !ok || shape.IndexCount == 0 {
			t.Fatalf("%s: shape = %+v, ok %v", name, shape, ok)
		}
		low, high := math.Inf(1), math.Inf(-1)
		for i := int(shape.FirstIndex); i < int(shape.FirstIndex+shape.IndexCount); i += 3 {
			a, normal := vertex(i)
			b, _ := vertex(i + 1)
			c, _ := vertex(i + 2)
			face := b.Sub(a).Cross(c.Sub(a))
			if face.Len() == 0 || face.Dot(a) <= 0 || face.Dot(normal) <= 0 {
				t.Fatalf("%s: triangle at index %d does not face out", name, i)
			}
			for _, p := range [3]math3d.Vec3{a, b, c} {
				low, high = min(low, p.X, p.Y, p.Z), max(high, p.X, p.Y, p.Z)
			}
		}
		if !near(low, -0.5, 1e-6) || !near(high, 0.5, 1e-6) {
			t.Errorf("%s: extent = [%v, %v], want [-0.5, 0.5]", name, low, high)
		}
	}
}

func TestInstancesGroupObjectsByMesh(t *testing.T) {
	const unknown = render.MeshID(99)
	library := NewLibrary()
	box, _ := library.Shape(render.MeshBox)
	sphere, _ := library.Shape(render.MeshSphere)
	at := func(mesh render.MeshID, x float64) render.DrawMesh {
		return render.DrawMesh{Mesh: mesh, Position: math3d.Vec3{X: x}}
	}

	var instances Instances
	draws, _, ok := instances.Add(nil, []render.DrawMesh{at(render.MeshSphere, 1)}, library, math3d.Vec3{})
	if !ok {
		t.Fatal("first layer: a known mesh was rejected")
	}
	draws, missing, ok := instances.Add(draws, []render.DrawMesh{
		at(render.MeshBox, 2), at(unknown, 3), at(render.MeshSphere, 4), at(render.MeshBox, 5), at(0, 6),
	}, library, math3d.Vec3{})
	if ok || missing != unknown {
		t.Errorf("unknown mesh = %d, ok %v; want %d, false", missing, ok, unknown)
	}

	want := []Draw{
		{Shape: sphere, FirstInstance: 0, InstanceCount: 1},
		{Shape: box, FirstInstance: 1, InstanceCount: 2},
		{Shape: sphere, FirstInstance: 3, InstanceCount: 1},
	}
	if len(draws) != len(want) {
		t.Fatalf("draws = %+v, want %+v", draws, want)
	}
	for i := range want {
		if draws[i] != want[i] {
			t.Errorf("draws[%d] = %+v, want %+v", i, draws[i], want[i])
		}
	}
	for i, x := range []float32{1, 2, 5, 4} {
		if got := instances.records[i].rows[0][3]; got != x {
			t.Errorf("record %d has X = %v, want %v", i, got, x)
		}
	}
	if got, want := len(instances.Bytes()), 4*InstanceStride; got != want {
		t.Errorf("upload = %d bytes, want %d", got, want)
	}
}

func TestInstanceZeroValuesAndPose(t *testing.T) {
	library := NewLibrary()
	far := math3d.Vec3{X: 1e8, Y: 1e8}
	var instances Instances
	instances.Add(nil, []render.DrawMesh{
		{Mesh: render.MeshBox},
		{
			Mesh: render.MeshBox, Position: far.Add(math3d.Vec3{X: 0.25}),
			Rotation: math3d.AxisAngle(math3d.Vec3{Z: 1}, math.Pi/2), Scale: math3d.Vec3{X: 2, Y: -3, Z: 4},
			Color: render.Color{R: 1, G: 2, B: -1, A: 0.5},
		},
	}, library, far)

	first := instances.records[0]
	if first.rows[0][0] != 1 || first.rows[1][1] != 1 || first.rows[2][2] != 1 || first.color != [4]uint8{255, 255, 255, 255} {
		t.Errorf("zero values = %+v, want original size and white", first)
	}
	second := instances.records[1]
	// A quarter turn sends X to Y and Y to -X.
	want := [3][4]float32{{0, -3, 0, 0.25}, {2, 0, 0, 0}, {0, 0, 4, 0}}
	for row := range want {
		for column := range want[row] {
			if !near(float64(second.rows[row][column]), float64(want[row][column]), 1e-6) {
				t.Fatalf("rows = %v, want %v", second.rows, want)
			}
		}
	}
	if second.color != [4]uint8{255, 255, 0, 255} {
		t.Errorf("color = %v, want clamped and opaque", second.color)
	}
}

func BenchmarkInstances10000(b *testing.B) {
	library := NewLibrary()
	objects := make([]render.DrawMesh, 10000)
	for i := range objects {
		objects[i] = render.DrawMesh{Mesh: render.MeshBox + render.MeshID(i%2), Position: math3d.Vec3{X: float64(i)}}
	}
	var instances Instances
	var draws []Draw
	b.ReportAllocs()
	for b.Loop() {
		instances.Reset()
		draws, _, _ = instances.Add(draws[:0], objects, library, math3d.Vec3{})
	}
}
