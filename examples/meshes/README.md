# 3D meshes

A small 3D scene with 2D drawing behind and in front of it. The 3D API is
experimental.

[![Run in your browser](https://img.shields.io/badge/Run_in_your_browser-2ea44f?style=for-the-badge)](https://dhannyell.github.io/arasy/examples/meshes/)

![A frame of the example](meshes.png)

## What it shows

- `DrawMesh` boxes and spheres that hide each other by distance.
- A `Camera3D` that turns around the scene, set in each frame.
- `Lighting3D` with an ambient light and two directional lights.
- A 2D moon in a lower layer and 2D text in a higher layer.
- A 2D label that follows a 3D point through `Camera3D.ProjectPoint`.

## Controls

- A/D or the left and right arrows: turn the camera.
- W/S or the up and down arrows: zoom.

## Run locally

From the repository root:

```bash
go run ./cmd/arasy dev ./examples/meshes/wasm
```

Then open the address that the command prints.

Native window:

```bash
go run ./cmd/arasy run ./examples/meshes/native
```
