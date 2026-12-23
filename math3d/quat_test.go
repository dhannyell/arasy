package math3d_test

import (
	"math"
	"testing"

	"github.com/dhannyell/arasy/math3d"
)

var (
	right   = math3d.Vec3{X: 1}
	forward = math3d.Vec3{Y: 1}
	up      = math3d.Vec3{Z: 1}
)

func near(a, b math3d.Vec3) bool { return a.Sub(b).Len() < 1e-9 }

func TestQuatTurnsByTheRightHandRule(t *testing.T) {
	turn := math3d.AxisAngle(up, math.Pi/2)
	if got := turn.Rotate(right); !near(got, forward) {
		t.Errorf("a quarter turn around up moved right to %v, want forward", got)
	}
	if got := turn.Inverse().Rotate(forward); !near(got, right) {
		t.Errorf("the inverse moved forward to %v, want right", got)
	}
}

func TestQuatThenAppliesTheReceiverFirst(t *testing.T) {
	yaw := math3d.AxisAngle(up, math.Pi/2)
	roll := math3d.AxisAngle(forward, math.Pi/2)
	want := roll.Rotate(yaw.Rotate(right))
	if got := yaw.Then(roll).Rotate(right); !near(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestZeroQuatMeansNoRotation(t *testing.T) {
	var zero math3d.Quat
	turn := math3d.AxisAngle(up, 1)
	if got := zero.Rotate(right); got != right {
		t.Errorf("zero.Rotate moved the vector to %v", got)
	}
	if zero.Then(turn) != turn || turn.Then(zero) != turn {
		t.Error("the zero value changed the rotation it was combined with")
	}
}

func TestQuatLerpTakesTheShortestPath(t *testing.T) {
	from := math3d.AxisAngle(up, 0.2)
	to := math3d.AxisAngle(up, 0.4)
	negated := math3d.Quat{X: -to.X, Y: -to.Y, Z: -to.Z, W: -to.W}
	want := math3d.AxisAngle(up, 0.3).Rotate(right)
	if got := from.Lerp(negated, 0.5).Rotate(right); !near(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// The bits must match on every architecture, because simulation uses them.
func TestRotationBitsAreStable(t *testing.T) {
	step := math3d.AxisAngle(math3d.Vec3{X: 0.3, Y: -0.7, Z: 0.5}, 0.013)
	pose, point := math3d.Quat{}, math3d.Vec3{X: 1.1, Y: 2.3, Z: -0.7}
	for range 1000 {
		pose = pose.Then(step).Normalize()
		point = step.Rotate(point)
	}
	got := [7]uint64{
		math.Float64bits(pose.X), math.Float64bits(pose.Y), math.Float64bits(pose.Z), math.Float64bits(pose.W),
		math.Float64bits(point.X), math.Float64bits(point.Y), math.Float64bits(point.Z),
	}
	want := [7]uint64{0x3fb22263b76aac28, 0xbfc5281f00a71e57, 0x3fbe3950dc5c745f, 0x3fef4034ff0773cf, 0x3fe474f5ebfd80f1, 0x400484d8dd472030, 0xbfab027085bb7fa2}
	if got != want {
		t.Errorf("got %#x", got)
	}
}
