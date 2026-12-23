package render_test

import (
	"math"
	"testing"

	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/math3d"
	"github.com/dhannyell/arasy/render"
)

func TestCamera3DKeepsUpAndRightOnTheScreen(t *testing.T) {
	viewport := math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 800, Y: 600})
	center := viewport.Center()
	cases := []struct {
		name      string
		eye       math3d.Vec3
		right, up math3d.Vec3
	}{
		{"level", math3d.Vec3{Y: -10}, math3d.Vec3{X: 1}, math3d.Vec3{Z: 1}},
		{"from above", math3d.Vec3{Z: 10}, math3d.Vec3{X: 1}, math3d.Vec3{Y: 1}},
		{"from below", math3d.Vec3{Z: -10}, math3d.Vec3{X: 1}, math3d.Vec3{Y: -1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			camera := render.Camera3D{Eye: c.eye, FOV: math.Pi / 2, Near: 0.1}
			// At distance 10 and 90 degrees, 300 pixels cover 10 units.
			for _, p := range []struct {
				point math3d.Vec3
				want  math2d.Vec2
			}{
				{math3d.Vec3{}, center},
				{c.right, center.Add(math2d.Vec2{X: 30})},
				{c.up, center.Add(math2d.Vec2{Y: -30})},
			} {
				got, _, ok := camera.ProjectPoint(p.point, viewport)
				if !ok || got.Sub(p.want).Len() > 1e-6 {
					t.Errorf("%v appears at %v (visible %v), want %v", p.point, got, ok, p.want)
				}
			}
		})
	}
}

func TestCamera3DRejectsPointsBeforeNear(t *testing.T) {
	camera := render.Camera3D{Eye: math3d.Vec3{Y: -10}, FOV: 1, Near: 0.5}
	for _, y := range []float64{-9.6, -10, -11} {
		if _, _, ok := camera.ProjectPoint(math3d.Vec3{Y: y}, math2d.Rect{}); ok {
			t.Errorf("a point at y=%v is visible", y)
		}
	}
}
