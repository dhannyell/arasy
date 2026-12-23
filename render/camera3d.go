package render

import (
	"math"

	"github.com/dhannyell/arasy/dmath"
	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/math3d"
)

// Camera3D is a perspective camera in the 3D world. It is experimental.
type Camera3D struct {
	// Eye is the camera position.
	Eye math3d.Vec3
	// Target is the point at the center of the view.
	Target math3d.Vec3
	// FOV is the vertical field of view in radians.
	FOV float64
	// Near is the distance to the closest visible point. It must be positive.
	Near float64
}

// Axes returns the unit vectors that point right, up and forward on the
// screen. They are zero when Eye equals Target. A camera that looks straight
// up or down keeps +X to the right.
func (c Camera3D) Axes() (right, up, forward math3d.Vec3) {
	forward = c.Target.Sub(c.Eye).Normalize()
	right = forward.Cross(math3d.Vec3{Z: 1})
	if right.Len() < 1e-6 {
		right = math3d.Vec3{X: math.Abs(forward.Z)}
	}
	right = right.Normalize()
	return right, right.Cross(forward), forward
}

// ProjectPoint returns where point appears in viewport and its distance along
// the view direction. It reports false for a point closer than Near.
func (c Camera3D) ProjectPoint(point math3d.Vec3, viewport math2d.Rect) (screen math2d.Vec2, depth float64, ok bool) {
	right, up, forward := c.Axes()
	offset := point.Sub(c.Eye)
	depth = offset.Dot(forward)
	if depth < c.Near || depth <= 0 {
		return math2d.Vec2{}, depth, false
	}

	half := c.FOV / 2
	focal := dmath.Cos(half) / dmath.Sin(half)
	scale := float64(focal*viewport.Height()/2) / depth
	center := viewport.Center()
	return math2d.Vec2{
		X: center.X + float64(offset.Dot(right)*scale),
		Y: center.Y - float64(offset.Dot(up)*scale), // screen Y grows down
	}, depth, true
}
