//go:build ((windows || linux || darwin) && (amd64 || arm64)) || js

package wgpurender

import (
	"fmt"
	"log/slog"

	"github.com/dhannyell/webgpu/wgpu"

	"github.com/dhannyell/arasy/internal/diagnostic"
	"github.com/dhannyell/arasy/internal/render/gpu/mesh3d"
	"github.com/dhannyell/arasy/internal/render/gpu/shaders"
	"github.com/dhannyell/arasy/internal/render/gpu/tess"
	"github.com/dhannyell/arasy/runtime"
)

const meshDepthFormat = wgpu.TextureFormatDepth32Float

// noMeshGroup marks a run that draws no 3D objects.
const noMeshGroup = -1

// meshRenderer draws the 3D objects of the frame. Each run of meshes goes to a
// target of its own with depth, and the 2D pass draws that target at the place
// of the run. The 2D passes therefore need no depth.
//
// The GPU objects are created by the first frame that draws a mesh.
type meshRenderer struct {
	library   *mesh3d.Library
	instances mesh3d.Instances
	draws     []mesh3d.Draw
	scene     []byte
	// groups lists the groups that this frame draws, and groupOf gives the
	// group of each run.
	groups  []meshGroup
	groupOf []int

	pipeline       *wgpu.RenderPipeline
	sceneBuffer    *wgpu.Buffer
	sceneBindGroup *wgpu.BindGroup
	vertexBuffer   *wgpu.Buffer
	indexBuffer    *wgpu.Buffer
	instanceBuffer *wgpu.Buffer
	instanceCap    int

	compositeLayout   *wgpu.BindGroupLayout
	compositePipeline *wgpu.RenderPipeline
	compositeSampler  *wgpu.Sampler

	depth         *wgpu.Texture
	depthView     *wgpu.TextureView
	targets       []meshTarget
	width, height int
}

// meshGroup is the range of draws that go to one target.
type meshGroup struct {
	firstDraw, drawCount int
}

// meshTarget holds the finished image of one group.
type meshTarget struct {
	texture   *wgpu.Texture
	view      *wgpu.TextureView
	bindGroup *wgpu.BindGroup
}

func (t *meshTarget) release() {
	if t.bindGroup != nil {
		t.bindGroup.Release()
		t.bindGroup = nil
	}
	releaseTextureView(&t.view)
	releaseTexture(&t.texture)
}

// prepareMeshes packs and uploads the 3D objects of the base pass.
func (r *Renderer) prepareMeshes(frame runtime.Frame, runs []tess.StreamRun, plans []passPlan, width, height int) error {
	m := &r.meshes
	m.groups, m.groupOf, m.draws = m.groups[:0], m.groupOf[:0], m.draws[:0]
	m.instances.Reset()

	hasMeshes, extraPass := false, false
	for _, run := range runs {
		if run.Kind == tess.DrawRunMesh {
			hasMeshes = true
			extraPass = extraPass || run.Pass != len(plans)-1
		}
	}
	if !hasMeshes {
		return nil
	}
	if extraPass {
		r.warnMesh("mesh-extra-pass", 0, "renderer: DrawMesh works only in the main command list; the extra pass skips it")
	}

	area := plans[len(plans)-1].camera.Resolve().Viewport
	scene, visible := mesh3d.AppendScene(m.scene[:0], frame.Camera3D, frame.Lighting3D, area, float64(width), float64(height))
	m.scene = scene
	if !visible {
		r.warnMesh("mesh-camera", 0, "renderer: DrawMesh needs a camera with a view, a FOV and a Near distance; call ctx.SetCamera3D in Render")
		return nil
	}
	if len(frame.Lighting3D.Directional) > mesh3d.MaxDirectionalLights {
		r.warnMesh("mesh-lights", 0, "renderer: too many directional lights; the extra ones are ignored", "limit", mesh3d.MaxDirectionalLights)
	}
	if m.library == nil {
		m.library = mesh3d.NewLibrary()
	}

	for _, run := range runs {
		group := noMeshGroup
		if run.Kind == tess.DrawRunMesh && run.Pass == len(plans)-1 {
			first := len(m.draws)
			draws, unknown, ok := m.instances.Add(m.draws, r.tess.Meshes(run), m.library, frame.Camera3D.Eye)
			m.draws = draws
			if !ok {
				r.warnMesh("mesh-unknown", uint64(unknown), "renderer: DrawMesh names an unknown mesh; object skipped", "mesh", unknown)
			}
			if len(m.draws) > first {
				group = len(m.groups)
				m.groups = append(m.groups, meshGroup{firstDraw: first, drawCount: len(m.draws) - first})
			}
		}
		m.groupOf = append(m.groupOf, group)
	}
	if len(m.groups) == 0 {
		return nil
	}

	if m.pipeline == nil {
		if err := r.createMeshPipelines(); err != nil {
			m.release()
			return fmt.Errorf("prepare 3D objects: %w", err)
		}
	}
	if err := r.ensureMeshTargets(len(m.groups), width, height); err != nil {
		return fmt.Errorf("prepare 3D objects: %w", err)
	}
	return r.uploadMeshes()
}

func (r *Renderer) warnMesh(code string, id uint64, message string, args ...any) {
	r.diagnostics.Log(r.log, slog.LevelWarn, diagnostic.Key{Code: code, ID: id}, message, args...)
}

func (r *Renderer) uploadMeshes() error {
	m := &r.meshes
	records := m.instances.Bytes()
	var err error
	m.instanceBuffer, m.instanceCap, err = r.growBuffer(m.instanceBuffer, m.instanceCap, len(records),
		"mesh instance", wgpu.BufferUsageVertex|wgpu.BufferUsageCopyDst)
	if err != nil {
		return err
	}
	if err := r.device.Queue.TryWriteBuffer(m.instanceBuffer, 0, records); err != nil {
		return fmt.Errorf("upload mesh instances: %w", err)
	}
	if err := r.device.Queue.TryWriteBuffer(m.sceneBuffer, 0, m.scene); err != nil {
		return fmt.Errorf("upload 3D camera and lights: %w", err)
	}
	return nil
}

func (r *Renderer) createMeshPipelines() error {
	m := &r.meshes
	var err error
	for _, buffer := range []struct {
		target **wgpu.Buffer
		label  string
		data   []byte
		usage  wgpu.BufferUsage
	}{
		{&m.vertexBuffer, "mesh vertex", m.library.Vertices, wgpu.BufferUsageVertex},
		{&m.indexBuffer, "mesh index", m.library.Indices, wgpu.BufferUsageIndex},
	} {
		if *buffer.target, err = r.newBuffer(buffer.label, len(buffer.data), buffer.usage|wgpu.BufferUsageCopyDst); err != nil {
			return err
		}
		if err := r.device.Queue.TryWriteBuffer(*buffer.target, 0, buffer.data); err != nil {
			return fmt.Errorf("upload %s buffer: %w", buffer.label, err)
		}
	}
	if m.sceneBuffer, err = r.newBuffer("mesh scene", mesh3d.SceneSize, wgpu.BufferUsageUniform|wgpu.BufferUsageCopyDst); err != nil {
		return err
	}

	module, err := r.device.Device.TryCreateShaderModule(&wgpu.ShaderModuleDescriptor{
		Label:      "Arasy mesh shader",
		WGSLSource: &wgpu.ShaderSourceWGSL{Code: shaders.Mesh3DWGSL},
	})
	if err != nil {
		return fmt.Errorf("create mesh shader: %w", err)
	}
	defer module.Release()
	m.pipeline, err = r.device.Device.TryCreateRenderPipeline(&wgpu.RenderPipelineDescriptor{
		Label: "Arasy mesh pipeline",
		Vertex: wgpu.VertexState{Module: module, EntryPoint: "vs_main", Buffers: []wgpu.VertexBufferLayout{
			{
				ArrayStride: mesh3d.VertexStride, StepMode: wgpu.VertexStepModeVertex,
				Attributes: []wgpu.VertexAttribute{
					{Format: wgpu.VertexFormatFloat32x3, Offset: 0, ShaderLocation: 0},
					{Format: wgpu.VertexFormatFloat32x3, Offset: 12, ShaderLocation: 1},
				},
			},
			{
				ArrayStride: uint64(mesh3d.InstanceStride), StepMode: wgpu.VertexStepModeInstance,
				Attributes: []wgpu.VertexAttribute{
					{Format: wgpu.VertexFormatFloat32x4, Offset: 0, ShaderLocation: 2},
					{Format: wgpu.VertexFormatFloat32x4, Offset: 16, ShaderLocation: 3},
					{Format: wgpu.VertexFormatFloat32x4, Offset: 32, ShaderLocation: 4},
					{Format: wgpu.VertexFormatUnorm8x4, Offset: 48, ShaderLocation: 5},
				},
			},
		}},
		Primitive: wgpu.PrimitiveState{
			Topology: wgpu.PrimitiveTopologyTriangleList, FrontFace: wgpu.FrontFaceCCW, CullMode: wgpu.CullModeBack,
		},
		DepthStencil: &wgpu.DepthStencilState{
			Format: meshDepthFormat, DepthWriteEnabled: wgpu.OptionalBoolTrue,
			// The depth is 1 at the camera and 0 at infinity.
			DepthCompare: wgpu.CompareFunctionGreater,
		},
		Multisample: wgpu.MultisampleState{Count: r.msaaSamples, Mask: ^uint32(0)},
		Fragment: &wgpu.FragmentState{Module: module, EntryPoint: "fs_main", Targets: []wgpu.ColorTargetState{{
			Format: r.device.Config.Format, WriteMask: wgpu.ColorWriteMaskAll,
		}}},
	})
	if err != nil {
		return fmt.Errorf("create mesh pipeline: %w", err)
	}
	layout := m.pipeline.GetBindGroupLayout(0)
	defer layout.Release()
	m.sceneBindGroup, err = r.device.Device.TryCreateBindGroup(&wgpu.BindGroupDescriptor{
		Layout:  layout,
		Entries: []wgpu.BindGroupEntry{{Binding: 0, Buffer: m.sceneBuffer, Size: mesh3d.SceneSize}},
	})
	if err != nil {
		return fmt.Errorf("create mesh bind group: %w", err)
	}

	m.compositeLayout, m.compositePipeline, m.compositeSampler, err = r.newCompositePipeline("mesh")
	return err
}

// ensureMeshTargets makes room for count groups of the given size. It never
// shrinks: a layer that shows meshes once usually shows them again.
func (r *Renderer) ensureMeshTargets(count, width, height int) error {
	m := &r.meshes
	if m.width != width || m.height != height {
		m.releaseTargets()
		m.width, m.height = width, height
	}
	var err error
	if m.depth == nil {
		m.depth, m.depthView, err = r.newMeshTexture("depth", meshDepthFormat, r.msaaSamples, wgpu.TextureUsageRenderAttachment)
		if err != nil {
			return err
		}
	}
	for len(m.targets) < count {
		var target meshTarget
		target.texture, target.view, err = r.newMeshTexture("target", r.device.Config.Format, 1,
			wgpu.TextureUsageRenderAttachment|wgpu.TextureUsageTextureBinding)
		if err != nil {
			return err
		}
		target.bindGroup, err = r.device.Device.TryCreateBindGroup(&wgpu.BindGroupDescriptor{
			Layout: m.compositeLayout,
			Entries: []wgpu.BindGroupEntry{
				{Binding: 0, TextureView: target.view},
				{Binding: 1, Sampler: m.compositeSampler},
			},
		})
		if err != nil {
			target.release()
			return fmt.Errorf("create mesh composite bind group: %w", err)
		}
		m.targets = append(m.targets, target)
	}
	return nil
}

func (r *Renderer) newMeshTexture(label string, format wgpu.TextureFormat, samples uint32, usage wgpu.TextureUsage) (*wgpu.Texture, *wgpu.TextureView, error) {
	texture, err := r.device.Device.TryCreateTexture(&wgpu.TextureDescriptor{
		Label:         "Arasy mesh " + label,
		Usage:         usage,
		Dimension:     wgpu.TextureDimension2D,
		Size:          wgpu.Extent3D{Width: uint32(r.meshes.width), Height: uint32(r.meshes.height), DepthOrArrayLayers: 1},
		Format:        format,
		MipLevelCount: 1,
		SampleCount:   samples,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("create mesh %s: %w", label, err)
	}
	view, err := texture.TryCreateView(nil)
	if err != nil {
		texture.Release()
		return nil, nil, fmt.Errorf("create mesh %s view: %w", label, err)
	}
	return texture, view, nil
}

// encodeMeshes draws each group to its target. It must run before the first
// screen pass, because it borrows the MSAA texture that this pass clears.
// beginWrites, when not nil, opens the GPU timing interval.
func (r *Renderer) encodeMeshes(encoder *wgpu.CommandEncoder, beginWrites *wgpu.PassTimestampWrites) error {
	m := &r.meshes
	for i, group := range m.groups {
		color := wgpu.RenderPassColorAttachment{
			View: r.msaaView, ResolveTarget: m.targets[i].view,
			LoadOp: wgpu.LoadOpClear, StoreOp: wgpu.StoreOpDiscard,
		}
		if r.msaaSamples <= 1 {
			color.View, color.ResolveTarget, color.StoreOp = m.targets[i].view, nil, wgpu.StoreOpStore
		}
		pass, err := encoder.TryBeginRenderPass(&wgpu.RenderPassDescriptor{
			Label:            "Arasy mesh pass",
			ColorAttachments: []wgpu.RenderPassColorAttachment{color},
			DepthStencilAttachment: &wgpu.RenderPassDepthStencilAttachment{
				View: m.depthView, DepthLoadOp: wgpu.LoadOpClear, DepthStoreOp: wgpu.StoreOpDiscard,
				StencilReadOnly: true, // the format has no stencil
			},
			TimestampWrites: beginWrites,
		})
		if err != nil {
			return fmt.Errorf("begin mesh pass: %w", err)
		}
		beginWrites = nil
		pass.SetPipeline(m.pipeline)
		pass.SetBindGroup(0, m.sceneBindGroup, nil)
		pass.SetVertexBuffer(0, m.vertexBuffer, 0, wgpu.WholeSize)
		pass.SetVertexBuffer(1, m.instanceBuffer, 0, wgpu.WholeSize)
		pass.SetIndexBuffer(m.indexBuffer, wgpu.IndexFormatUint16, 0, wgpu.WholeSize)
		for _, draw := range m.draws[group.firstDraw : group.firstDraw+group.drawCount] {
			pass.DrawIndexed(draw.Shape.IndexCount, draw.InstanceCount, draw.Shape.FirstIndex, 0, draw.FirstInstance)
		}
		err = pass.TryEnd()
		pass.Release()
		if err != nil {
			return fmt.Errorf("end mesh pass: %w", err)
		}
	}
	return nil
}

// drawMeshGroup draws the finished image of a run of meshes into a 2D pass.
func (r *Renderer) drawMeshGroup(pass *wgpu.RenderPassEncoder, runIndex int) {
	m := &r.meshes
	if runIndex >= len(m.groupOf) || m.groupOf[runIndex] == noMeshGroup {
		return
	}
	pass.SetPipeline(m.compositePipeline)
	pass.SetBindGroup(0, m.targets[m.groupOf[runIndex]].bindGroup, nil)
	pass.Draw(3, 1, 0, 0)
}

func (m *meshRenderer) releaseTargets() {
	for i := range m.targets {
		m.targets[i].release()
	}
	m.targets = nil
	releaseTextureView(&m.depthView)
	releaseTexture(&m.depth)
}

func (m *meshRenderer) release() {
	m.releaseTargets()
	m.groups, m.groupOf = nil, nil
	if m.sceneBindGroup != nil {
		m.sceneBindGroup.Release()
		m.sceneBindGroup = nil
	}
	if m.compositeLayout != nil {
		m.compositeLayout.Release()
		m.compositeLayout = nil
	}
	releasePipeline(&m.pipeline)
	releasePipeline(&m.compositePipeline)
	releaseSampler(&m.compositeSampler)
	releaseBuffer(&m.sceneBuffer)
	releaseBuffer(&m.vertexBuffer)
	releaseBuffer(&m.indexBuffer)
	releaseBuffer(&m.instanceBuffer)
	m.instanceCap = 0
}
