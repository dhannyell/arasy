# 3D mesh benchmark

[![Run in your browser](https://img.shields.io/badge/Run_in_your_browser-2ea44f?style=for-the-badge)](https://dhannyell.github.io/arasy/examples/bench/meshbench/)

![A frame of the benchmark](meshbench.png)

Many spinning boxes and spheres. Each object is one `DrawMesh` command.

```bash
go run ./cmd/arasy dev ./examples/bench/meshbench/wasm -a 127.0.0.1:8095
```

Native window without vertical sync:

```bash
go run ./examples/bench/meshbench/native -count 10000
```

- `UP` multiplies the number of objects by 10, and `DOWN` divides it by 10.
- The text shows the frame time, the CPU time of the render step and the GPU
  time. The log repeats the same line in each host report.
