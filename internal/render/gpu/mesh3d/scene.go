package mesh3d

import (
	"encoding/binary"
	"math"

	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/math3d"
	"github.com/dhannyell/arasy/render"
)

// MaxDirectionalLights is how many directional lights the shader has.
const MaxDirectionalLights = 4

// SceneSize is the byte size of the uniform with the camera and the lights:
// a matrix, the ambient light, and a direction and a color for each light.
const SceneSize = 4 * (16 + 4 + 2*4*MaxDirectionalLights)

// AppendScene appends the shader's uniform to dst. The camera fills area, a
// part of a target that measures width by height pixels. It reports false when
// the camera cannot show anything, for example because the game did not set it.
func AppendScene(dst []byte, camera render.Camera3D, lighting render.Lighting3D, area math2d.Rect, width, height float64) ([]byte, bool) {
	right, up, forward := camera.Axes()
	if forward == (math3d.Vec3{}) || !(camera.FOV > 0 && camera.FOV < math.Pi) || !(camera.Near > 0) ||
		!(area.Width() > 0 && area.Height() > 0) {
		return dst, false
	}

	// The focal length is in pixels, which keeps the same scale on both axes.
	focal := area.Height() / 2 / math.Tan(camera.FOV/2)
	center := area.Center()
	offsetX, offsetY := 2*center.X/width-1, 1-2*center.Y/height
	rowX := right.Mul(2 * focal / width).Add(forward.Mul(offsetX))
	rowY := up.Mul(2 * focal / height).Add(forward.Mul(offsetY))

	// The depth is near/distance: 1 at the near plane and 0 at infinity. This
	// keeps float32 precise at a distance and needs no far plane.
	for _, column := range [4][4]float64{
		{rowX.X, rowY.X, 0, forward.X},
		{rowX.Y, rowY.Y, 0, forward.Y},
		{rowX.Z, rowY.Z, 0, forward.Z},
		{0, 0, camera.Near, 0},
	} {
		dst = appendVec4(dst, column)
	}

	dst = appendVec4(dst, linearColor(lighting.Ambient))
	var toLight, color [MaxDirectionalLights][4]float64
	for i, light := range lighting.Directional[:min(len(lighting.Directional), MaxDirectionalLights)] {
		direction := light.Direction.Normalize()
		toLight[i] = [4]float64{-direction.X, -direction.Y, -direction.Z}
		color[i] = linearColor(light.Color)
	}
	for _, value := range toLight {
		dst = appendVec4(dst, value)
	}
	for _, value := range color {
		dst = appendVec4(dst, value)
	}
	return dst, true
}

// linearColor removes the sRGB curve, because light adds up only in linear
// values.
func linearColor(color render.Color) [4]float64 {
	return [4]float64{linear(color.R), linear(color.G), linear(color.B)}
}

func linear(value float64) float64 {
	if value <= 0.04045 {
		return max(value, 0) / 12.92
	}
	return math.Pow((value+0.055)/1.055, 2.4)
}

func appendVec4(dst []byte, value [4]float64) []byte {
	for _, component := range value {
		dst = binary.LittleEndian.AppendUint32(dst, math.Float32bits(float32(component)))
	}
	return dst
}
