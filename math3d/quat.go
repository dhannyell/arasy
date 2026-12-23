package math3d

import (
	"math"

	"github.com/dhannyell/arasy/dmath"
)

// Quat is a rotation. Create one with AxisAngle and combine rotations with
// Then. The zero value means no rotation.
type Quat struct {
	X, Y, Z, W float64
}

// AxisAngle returns the rotation of radians around axis. A positive angle
// turns counterclockwise when axis points at the viewer. The axis can have any
// length; a zero axis gives no rotation.
func AxisAngle(axis Vec3, radians float64) Quat {
	unit := axis.Normalize()
	if unit == (Vec3{}) {
		return Quat{W: 1}
	}
	half := radians / 2
	v := unit.Mul(dmath.Sin(half))
	return Quat{X: v.X, Y: v.Y, Z: v.Z, W: dmath.Cos(half)}.Normalize()
}

// Then returns the rotation that applies q first and next second.
func (q Quat) Then(next Quat) Quat {
	a, b := next.orIdentity(), q.orIdentity()
	return Quat{
		X: float64(a.W*b.X) + float64(a.X*b.W) + float64(a.Y*b.Z) - float64(a.Z*b.Y),
		Y: float64(a.W*b.Y) - float64(a.X*b.Z) + float64(a.Y*b.W) + float64(a.Z*b.X),
		Z: float64(a.W*b.Z) + float64(a.X*b.Y) - float64(a.Y*b.X) + float64(a.Z*b.W),
		W: float64(a.W*b.W) - float64(a.X*b.X) - float64(a.Y*b.Y) - float64(a.Z*b.Z),
	}
}

// Inverse returns the rotation that undoes q.
func (q Quat) Inverse() Quat { return Quat{X: -q.X, Y: -q.Y, Z: -q.Z, W: q.W} }

// Rotate returns v turned by q.
func (q Quat) Rotate(v Vec3) Vec3 {
	axis := Vec3{q.X, q.Y, q.Z}
	t := axis.Cross(v).Mul(2)
	return v.Add(t.Mul(q.W)).Add(axis.Cross(t))
}

// Normalize removes the length error that many Then calls accumulate.
func (q Quat) Normalize() Quat {
	length := math.Sqrt(q.dot(q))
	if length == 0 {
		return Quat{W: 1}
	}
	return Quat{q.X / length, q.Y / length, q.Z / length, q.W / length}
}

// Lerp returns the rotation between q and target at t, from 0 to 1, along the
// shortest path. The speed is not constant for large angles.
func (q Quat) Lerp(target Quat, t float64) Quat {
	a, b := q.orIdentity(), target.orIdentity()
	from, to := 1-t, t
	if a.dot(b) < 0 {
		to = -t // b and -b are the same rotation; take the near one.
	}
	return Quat{
		X: float64(a.X*from) + float64(b.X*to),
		Y: float64(a.Y*from) + float64(b.Y*to),
		Z: float64(a.Z*from) + float64(b.Z*to),
		W: float64(a.W*from) + float64(b.W*to),
	}.Normalize()
}

func (q Quat) dot(other Quat) float64 {
	return float64(q.X*other.X) + float64(q.Y*other.Y) + float64(q.Z*other.Z) + float64(q.W*other.W)
}

func (q Quat) orIdentity() Quat {
	if q == (Quat{}) {
		return Quat{W: 1}
	}
	return q
}
