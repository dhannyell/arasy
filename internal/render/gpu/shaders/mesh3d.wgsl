// Opaque 3D objects with ambient and directional light.

struct Scene {
  clip : mat4x4f,
  ambient : vec4f,
  to_light : array<vec4f, 4>,
  light_color : array<vec4f, 4>,
}

@group(0) @binding(0) var<uniform> scene : Scene;

struct VSIn {
  @location(0) position : vec3f,
  @location(1) normal : vec3f,
  // The 3x4 matrix from mesh space to the world, relative to the eye.
  @location(2) row0 : vec4f,
  @location(3) row1 : vec4f,
  @location(4) row2 : vec4f,
  @location(5) color : vec4f,
}

struct VSOut {
  @builtin(position) pos : vec4f,
  @location(0) normal : vec3f,
  @location(1) color : vec3f,
}

fn to_world(in : VSIn, v : vec4f) -> vec3f {
  return vec3f(dot(in.row0, v), dot(in.row1, v), dot(in.row2, v));
}

fn to_linear(c : vec3f) -> vec3f {
  return select(pow((c + 0.055) / 1.055, vec3f(2.4)), c / 12.92, c <= vec3f(0.04045));
}

fn to_srgb(c : vec3f) -> vec3f {
  return select(1.055 * pow(c, vec3f(1.0 / 2.4)) - 0.055, c * 12.92, c <= vec3f(0.0031308));
}

@vertex
fn vs_main(in : VSIn) -> VSOut {
  // A stretched surface needs the inverse scale on its normal. Each matrix
  // column is a rotated axis times its scale, so its squared length is the
  // squared scale. The limit avoids a division by zero on a flat object.
  let scale2 = in.row0.xyz * in.row0.xyz + in.row1.xyz * in.row1.xyz + in.row2.xyz * in.row2.xyz;
  let normal = in.normal / max(scale2, vec3f(1e-12));

  var out : VSOut;
  out.pos = scene.clip * vec4f(to_world(in, vec4f(in.position, 1.0)), 1.0);
  out.normal = to_world(in, vec4f(normal, 0.0));
  out.color = to_linear(in.color.rgb);
  return out;
}

@fragment
fn fs_main(in : VSOut) -> @location(0) vec4f {
  let normal = normalize(in.normal);
  var light = scene.ambient.rgb;
  for (var i = 0; i < 4; i++) {
    light += scene.light_color[i].rgb * max(dot(normal, scene.to_light[i].xyz), 0.0);
  }
  return vec4f(to_srgb(min(in.color * light, vec3f(1.0))), 1.0);
}
