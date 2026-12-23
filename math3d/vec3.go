package math3d

import "math"

// Vec3 is a point or a direction in 3D world space.
type Vec3 struct {
	X, Y, Z float64
}

// Add returns v + other.
func (v Vec3) Add(other Vec3) Vec3 {
	return Vec3{v.X + other.X, v.Y + other.Y, v.Z + other.Z}
}

// Sub returns the vector from other to v.
func (v Vec3) Sub(other Vec3) Vec3 {
	return Vec3{v.X - other.X, v.Y - other.Y, v.Z - other.Z}
}

// Mul returns v scaled by scalar.
func (v Vec3) Mul(scalar float64) Vec3 {
	return Vec3{float64(v.X * scalar), float64(v.Y * scalar), float64(v.Z * scalar)}
}

// Dot returns the dot product of v and other.
func (v Vec3) Dot(other Vec3) float64 {
	return float64(v.X*other.X) + float64(v.Y*other.Y) + float64(v.Z*other.Z)
}

// Cross returns the vector perpendicular to v and other, by the right-hand
// rule.
func (v Vec3) Cross(other Vec3) Vec3 {
	return Vec3{
		X: float64(v.Y*other.Z) - float64(v.Z*other.Y),
		Y: float64(v.Z*other.X) - float64(v.X*other.Z),
		Z: float64(v.X*other.Y) - float64(v.Y*other.X),
	}
}

// Len returns the length of v.
func (v Vec3) Len() float64 { return math.Sqrt(v.Dot(v)) }

// Normalize returns the unit vector in the direction of v. The zero vector
// stays zero.
func (v Vec3) Normalize() Vec3 {
	length := v.Len()
	if length == 0 {
		return Vec3{}
	}
	return Vec3{v.X / length, v.Y / length, v.Z / length}
}

// Lerp returns the point between v and target at t, from 0 to 1.
func (v Vec3) Lerp(target Vec3, t float64) Vec3 {
	return v.Add(target.Sub(v).Mul(t))
}
