//go:build ((windows || linux || darwin) && (amd64 || arm64)) || js

package wgpurender

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/dhannyell/arasy/asset"
	"github.com/dhannyell/arasy/internal/diagnostic"
	"github.com/dhannyell/arasy/internal/render/frameplan"
	gpubuffer "github.com/dhannyell/arasy/internal/render/gpu/buffer"
	"github.com/dhannyell/arasy/internal/render/gpu/fontatlas"
	"github.com/dhannyell/arasy/internal/render/gpu/particlegpu"
	"github.com/dhannyell/arasy/internal/render/gpu/shaders"
	"github.com/dhannyell/arasy/internal/render/gpu/tess"
	"github.com/dhannyell/arasy/internal/render/slugcore"
	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/render"
	"github.com/dhannyell/arasy/runtime"
	"github.com/dhannyell/webgpu/wgpu"
)

// msaaSampleCount falls back when the mode is invalid or the selected surface
// format rejects an optional sample count.
func msaaSampleCount(
	mode render.MSAAMode,
	formatFeatures bool,
	validate func(uint32) error,
	log *slog.Logger,
) uint32 {
	if log == nil {
		log = slog.Default()
	}
	samples, ok := mode.Samples()
	if !ok {
		log.Warn("unknown MSAA mode, using the default",
			"requested", uint8(mode), "fallback", samples)
	}
	if samples != 1 && samples != 4 {
		var err error
		switch {
		case !formatFeatures:
			err = fmt.Errorf("adapter-specific format features unavailable")
		case validate == nil:
			err = fmt.Errorf("surface format capability probe unavailable")
		default:
			err = validate(uint32(samples))
		}
		if err != nil {
			log.Warn("MSAA level unsupported by this surface format, using the default",
				"requested", samples, "fallback", 4, "err", err)
			samples = 4
		}
	}
	return uint32(samples)
}

// Renderer is the streaming renderer for a wgpu surface. The native and the
// browser hosts use it.
type Renderer struct {
	device   *Device
	clear    render.Color
	log      *slog.Logger
	manifest asset.Manifest

	fontProvider   *fontatlas.Provider
	particles      *gpuParticles
	textures       []gpuTexture
	missingTexture gpuTexture
	// spriteArray holds every declared texture when their sizes match, so
	// sprites of different textures draw in one run.
	spriteArray          spriteTextureArray
	spriteArrayBindGroup *wgpu.BindGroup
	spriteArrayEnabled   bool
	texSizes             tess.TexSizes
	textAtlases          map[tess.AtlasKey]gpuTextAtlas
	spriteBatches        map[render.SpriteBatchID]*spriteBatch
	tess                 tess.Builder
	slug                 nativeSlug

	// Retained text batches. Pass maps are scratch of one frame, except
	// passTextBatches, which keeps the private copies between frames.
	textBatches     map[render.TextBatchID]*gpuTextBatch
	passTextBatches map[passTextBatchKey]*gpuTextBatch
	passTextIDs     [][]render.TextBatchID
	passTextResult  map[passTextBatchKey]*gpuTextBatch
	passTextUsed    map[passTextBatchKey]struct{}
	passTextPrimary map[render.TextBatchID]int
	// textBatchRuns is parallel to the frame's runs.
	textBatchRuns []*gpuTextBatch

	solidPipeline           *wgpu.RenderPipeline
	texturedPipeline        *wgpu.RenderPipeline
	spritePipeline          *wgpu.RenderPipeline
	textGlyphPipeline       *wgpu.RenderPipeline
	targetSolidPipeline     *wgpu.RenderPipeline
	targetTexturedPipeline  *wgpu.RenderPipeline
	targetSpritePipeline    *wgpu.RenderPipeline
	targetTextGlyphPipeline *wgpu.RenderPipeline
	spritePipelineLayout    *wgpu.PipelineLayout
	textGlyphPipelineLayout *wgpu.PipelineLayout
	// Animated retained sprite batches: flip-book and bounce run in the vertex
	// shader, so the pipeline needs its own layout (animation records at
	// binding 4, a larger dynamic uniform slot at binding 3).
	spriteBatchAnimPipelineLayout *wgpu.PipelineLayout
	spriteBatchAnimPipeline       *wgpu.RenderPipeline
	targetSpriteBatchAnimPipeline *wgpu.RenderPipeline
	// Sprite array variants exist only when spriteArrayEnabled.
	spriteArrayPipelineLayout          *wgpu.PipelineLayout
	spriteBatchAnimArrayPipelineLayout *wgpu.PipelineLayout
	spriteArrayPipeline                *wgpu.RenderPipeline
	spriteArrayAddPipeline             *wgpu.RenderPipeline
	spriteBatchAnimArrayPipeline       *wgpu.RenderPipeline
	targetSpriteArrayPipeline          *wgpu.RenderPipeline
	targetSpriteArrayAddPipeline       *wgpu.RenderPipeline
	targetSpriteBatchAnimArrayPipeline *wgpu.RenderPipeline
	mipPipeline                        *wgpu.RenderPipeline
	postSampler                        *wgpu.Sampler
	postPipelines                      map[string]*wgpu.RenderPipeline
	postUniforms                       []*wgpu.Buffer
	postSceneA                         postTarget
	postSceneB                         postTarget
	postBloom                          []postTarget
	postWidth                          int
	postHeight                         int
	postDisabled                       bool
	// postBindGroups caches one bind group per {pipeline, sampled targets,
	// uniform slot}; a steady chain creates none per frame. Released whenever
	// a post target is recreated.
	postBindGroups map[postBindKey]*wgpu.BindGroup
	// postUniformScratch stages one uniform write per effect without
	// allocating.
	postUniformScratch [postUniformSize]byte

	// Additive variants of the command pipelines, selected per draw run when
	// a command sets BlendAdditive. Same shaders, different blend state.
	solidAddPipeline           *wgpu.RenderPipeline
	texturedAddPipeline        *wgpu.RenderPipeline
	spriteAddPipeline          *wgpu.RenderPipeline
	textGlyphAddPipeline       *wgpu.RenderPipeline
	targetSolidAddPipeline     *wgpu.RenderPipeline
	targetTexturedAddPipeline  *wgpu.RenderPipeline
	targetSpriteAddPipeline    *wgpu.RenderPipeline
	targetTextGlyphAddPipeline *wgpu.RenderPipeline
	textureSampler             *wgpu.Sampler
	mipSampler                 *wgpu.Sampler

	solidBuffer           *wgpu.Buffer
	solidCap              int
	texBuffer             *wgpu.Buffer
	texCap                int
	spriteBuffer          *wgpu.Buffer
	spriteCap             int
	textGlyphBuffer       *wgpu.Buffer
	textGlyphCap          int
	textLabelBuffer       *wgpu.Buffer
	textLabelCap          int
	spriteUniform         *wgpu.Buffer
	spriteUniformCap      int
	spriteUniformSlotSize int
	spriteUniformOffsets  []uint32
	spriteUniformEntries  []uniformEntry
	// One dynamic-offset slot per animated DrawSpriteBatch command per frame;
	// each slot packs the effective camera plus the command's render clock.
	batchAnimUniform         *wgpu.Buffer
	batchAnimUniformCap      int
	batchAnimUniformSlotSize int
	batchAnimOffsets         []uint32
	batchAnimScratch         [tess.SpriteBatchAnimUniformSize]byte
	// spriteBatchRuns is parallel to the frame's runs.
	spriteBatchRuns []*spriteBatch
	// Retained batch accounting of the last frame.
	frameRetainedContentBytes uint64
	frameVisibleSprites       int
	frameVisibleLabels        int
	frameRetainedDraws        int
	tessPassFrames            []tess.Frame
	passPlans                 []passPlan
	particleGroupOf           []int

	msaaTexture *wgpu.Texture
	msaaView    *wgpu.TextureView
	msaaWidth   int
	msaaHeight  int
	msaaSamples uint32

	// Offscreen particle compositing, active when particleScale > 0: each
	// contiguous run of particle commands renders into one pooled
	// single-sample target and is composited back at its painter-order
	// position by a fullscreen triangle.
	particleScale     float64
	compositeLayout   *wgpu.BindGroupLayout
	compositePipeline *wgpu.RenderPipeline
	compositeSampler  *wgpu.Sampler
	particleTargets   []particleTarget
	particleTargetW   int
	particleTargetH   int

	meshes meshRenderer

	// timing is nil unless the device granted timestamp-query, and sampling is
	// additionally gated by timeGPU so the option can be toggled at runtime.
	timing  *gpuTiming
	timeGPU bool

	diagnostics diagnostic.Once
	planner     frameplan.Planner
	err         error
	// presentedFrame stays false for skipped/reconfigured surfaces and flips
	// only after the first successful surface.Present call.
	presentedFrame     bool
	timeCPU            bool
	cpuTess, cpuUpload time.Duration
	cpuEncode          time.Duration
	cpuPhasesSet       bool
	// cpuFrame separates queue submission, CPU work and surface acquisition.
	cpuFrame CPUFrameTiming
	// presentWait is how long the last frame blocked on presentation
	// (surface acquire plus present). With vsync this is the vblank wait —
	// idle time, not work — so it must be reported apart from the CPU
	// phases or "render time" reads like saturation.
	presentWait time.Duration
}

var _ runtime.FrameRenderer = (*Renderer)(nil)

// New creates a renderer on d, a device with a configured surface. The
// renderer owns d from this call, including on error.
func New(
	d *Device,
	clear render.Color,
	manifest asset.Manifest,
	msaa render.MSAAMode,
	particleScale float64,
	outlines slugcore.Factory,
	log *slog.Logger,
) (renderer *Renderer, err error) {
	if log == nil {
		log = slog.Default()
	}
	provider, err := fontatlas.New(manifest)
	if err != nil {
		d.Destroy()
		return nil, fmt.Errorf("create font atlas provider: %w", err)
	}
	renderer = &Renderer{
		device:        d,
		clear:         clear,
		log:           log,
		manifest:      manifest,
		fontProvider:  provider,
		textAtlases:   make(map[tess.AtlasKey]gpuTextAtlas),
		spriteBatches: make(map[render.SpriteBatchID]*spriteBatch),

		textBatches:     make(map[render.TextBatchID]*gpuTextBatch),
		passTextBatches: make(map[passTextBatchKey]*gpuTextBatch),
		passTextResult:  make(map[passTextBatchKey]*gpuTextBatch),
		passTextUsed:    make(map[passTextBatchKey]struct{}),
		passTextPrimary: make(map[render.TextBatchID]int),

		msaaSamples:   msaaSampleCount(msaa, d.FormatFeatures, d.validateMSAASampleCount, log),
		particleScale: particleScale,
	}
	if outlines != nil {
		renderer.slug.engine = outlines(provider.Face)
		renderer.tess.SetSlugText(renderer.slug.engine)
	}
	defer func() {
		if err != nil {
			renderer.Close()
			renderer = nil
		}
	}()

	if err = renderer.createPipelines(); err != nil {
		return nil, err
	}
	if err = renderer.createPostResources(); err != nil {
		log.Warn("post-processing disabled", "err", err)
		renderer.postDisabled = true
	}
	if err = renderer.createSamplers(); err != nil {
		return nil, err
	}
	if err = renderer.createBuffers(); err != nil {
		return nil, err
	}
	resources := renderer.textureResources()
	renderer.textures, renderer.texSizes, renderer.spriteArray = buildTextures(manifest, resources, log)
	if renderer.spriteArray.texture != nil {
		renderer.spriteArrayEnabled = true
		if err = renderer.createSpriteArrayPipelines(); err != nil {
			return nil, err
		}
	}
	renderer.missingTexture, err = buildMissingTexture(resources)
	if err != nil {
		return nil, fmt.Errorf("create missing texture placeholder: %w", err)
	}
	if err = renderer.rebuildSpriteBindGroups(); err != nil {
		return nil, err
	}
	hasTargets := manifestHasDynamicTextures(manifest)
	renderer.particles, err = newGpuParticles(
		d.Device, d.Queue, manifest, renderer.textures, d.Config.Format, renderer.msaaSamples, particleScale > 0, hasTargets,
	)
	if err != nil && renderer.particleScale > 0 {
		log.Warn("particle offscreen pipelines unavailable, using direct rendering", "err", err)
		renderer.particleScale = 0
		renderer.particles, err = newGpuParticles(
			d.Device, d.Queue, manifest, renderer.textures, d.Config.Format, renderer.msaaSamples, false, hasTargets,
		)
	}
	if err != nil {
		// Particle effects are optional presentation. Keep the host usable when a
		// driver rejects the compute/indirect pipeline.
		log.Warn("particle renderer disabled", "err", err)
		renderer.particles = nil
	}
	if renderer.particles != nil && renderer.particleScale > 0 {
		if err = renderer.createCompositePipeline(); err != nil {
			renderer.disableParticleOffscreen(err)
			err = nil
		}
	}
	if renderer.timing, err = newGPUTiming(d); err != nil {
		// The adapter granted the feature but its query resources would not
		// build. Telemetry is not worth failing a window over.
		log.Warn("GPU timing disabled", "err", err)
		renderer.timing = nil
		err = nil
	}
	return renderer, nil
}

// createCompositePipeline builds the pipeline that puts the offscreen particles
// into the main pass.
func (r *Renderer) createCompositePipeline() error {
	var err error
	r.compositeLayout, r.compositePipeline, r.compositeSampler, err = r.newCompositePipeline("particle")
	return err
}

// newCompositePipeline builds a fullscreen-triangle pipeline that blends one
// offscreen target into the MSAA main pass with premultiplied source-over, plus
// the bind group layout and the sampler of these targets. On error, the caller
// releases the objects that are not nil.
func (r *Renderer) newCompositePipeline(label string) (layout *wgpu.BindGroupLayout, pipeline *wgpu.RenderPipeline, sampler *wgpu.Sampler, err error) {
	if layout, err = r.device.Device.TryCreateBindGroupLayout(&wgpu.BindGroupLayoutDescriptor{
		Entries: []wgpu.BindGroupLayoutEntry{
			{
				Binding:    0,
				Visibility: wgpu.ShaderStageFragment,
				Texture: wgpu.TextureBindingLayout{
					SampleType:    wgpu.TextureSampleTypeFloat,
					ViewDimension: wgpu.TextureViewDimension2D,
				},
			},
			{
				Binding:    1,
				Visibility: wgpu.ShaderStageFragment,
				Sampler:    wgpu.SamplerBindingLayout{Type: wgpu.SamplerBindingTypeFiltering},
			},
		},
	}); err != nil {
		return layout, pipeline, sampler, fmt.Errorf("create bind group layout: %w", err)
	}
	pipelineLayout, err := r.device.Device.TryCreatePipelineLayout(
		&wgpu.PipelineLayoutDescriptor{BindGroupLayouts: []*wgpu.BindGroupLayout{layout}},
	)
	if err != nil {
		return layout, pipeline, sampler, fmt.Errorf("create pipeline layout: %w", err)
	}
	defer pipelineLayout.Release()
	module, err := r.device.Device.TryCreateShaderModule(&wgpu.ShaderModuleDescriptor{
		Label:      "Arasy " + label + " composite shader",
		WGSLSource: &wgpu.ShaderSourceWGSL{Code: shaders.ParticlesCompositeWGSL},
	})
	if err != nil {
		return layout, pipeline, sampler, fmt.Errorf("create shader: %w", err)
	}
	defer module.Release()
	pipeline, err = r.device.Device.TryCreateRenderPipeline(&wgpu.RenderPipelineDescriptor{
		Label:       "Arasy " + label + " composite pipeline",
		Layout:      pipelineLayout,
		Vertex:      wgpu.VertexState{Module: module, EntryPoint: "vs_main"},
		Primitive:   wgpu.PrimitiveState{Topology: wgpu.PrimitiveTopologyTriangleList},
		Multisample: wgpu.MultisampleState{Count: r.msaaSamples, Mask: ^uint32(0)},
		Fragment: &wgpu.FragmentState{
			Module:     module,
			EntryPoint: "fs_main",
			Targets: []wgpu.ColorTargetState{{
				Format: r.device.Config.Format, Blend: premultipliedBlend(), WriteMask: wgpu.ColorWriteMaskAll,
			}},
		},
	})
	if err != nil {
		return layout, pipeline, sampler, fmt.Errorf("create pipeline: %w", err)
	}
	sampler, err = r.device.Device.TryCreateSampler(
		&wgpu.SamplerDescriptor{MagFilter: wgpu.FilterModeLinear, MinFilter: wgpu.FilterModeLinear, MaxAnisotropy: 1},
	)
	if err != nil {
		return layout, pipeline, sampler, fmt.Errorf("create sampler: %w", err)
	}
	return layout, pipeline, sampler, nil
}

func (r *Renderer) disableParticleOffscreen(err error) {
	r.log.Warn("particle offscreen compositing disabled", "err", err)
	r.particleScale = 0
	r.releaseParticleTargets()
	releasePipeline(&r.compositePipeline)
	releaseSampler(&r.compositeSampler)
	if r.compositeLayout != nil {
		r.compositeLayout.Release()
		r.compositeLayout = nil
	}
}

// particleTarget is one pooled offscreen target plus its composite bind group.
type particleTarget struct {
	texture   *wgpu.Texture
	view      *wgpu.TextureView
	bindGroup *wgpu.BindGroup
}

// particleTargetDims returns the offscreen target size for the given surface
// dimensions and Config.ParticleOffscreenScale.
func particleTargetDims(w, h int, scale float64) (int, int) {
	return max(1, int(math.Ceil(float64(w)*scale))), max(1, int(math.Ceil(float64(h)*scale)))
}

// ensureParticleTargets grows the pooled offscreen targets to n and rebuilds
// the pool when the composite dimensions change. The pool never shrinks: its
// high-water mark is the largest number of interleaved particle groups a
// frame has produced.
func (r *Renderer) ensureParticleTargets(n, ow, oh int) error {
	if ow != r.particleTargetW || oh != r.particleTargetH {
		r.releaseParticleTargets()
		r.particleTargetW, r.particleTargetH = ow, oh
	}
	for len(r.particleTargets) < n {
		texture, err := r.device.Device.TryCreateTexture(&wgpu.TextureDescriptor{
			Label:         "Arasy particle offscreen target",
			Usage:         wgpu.TextureUsageRenderAttachment | wgpu.TextureUsageTextureBinding,
			Dimension:     wgpu.TextureDimension2D,
			Size:          wgpu.Extent3D{Width: uint32(ow), Height: uint32(oh), DepthOrArrayLayers: 1},
			Format:        r.device.Config.Format,
			MipLevelCount: 1,
			SampleCount:   1,
		})
		if err != nil {
			return fmt.Errorf("create particle offscreen target: %w", err)
		}
		view, err := texture.TryCreateView(nil)
		if err != nil {
			texture.Release()
			return fmt.Errorf("create particle offscreen view: %w", err)
		}
		bindGroup, err := r.device.Device.TryCreateBindGroup(&wgpu.BindGroupDescriptor{
			Layout: r.compositeLayout,
			Entries: []wgpu.BindGroupEntry{
				{Binding: 0, TextureView: view},
				{Binding: 1, Sampler: r.compositeSampler},
			},
		})
		if err != nil {
			view.Release()
			texture.Release()
			return fmt.Errorf("create particle composite bind group: %w", err)
		}
		r.particleTargets = append(r.particleTargets, particleTarget{texture: texture, view: view, bindGroup: bindGroup})
	}
	return nil
}

func (r *Renderer) releaseParticleTargets() {
	for _, t := range r.particleTargets {
		if t.bindGroup != nil {
			t.bindGroup.Release()
		}
		releaseTextureView(&t.view)
		releaseTexture(&t.texture)
	}
	r.particleTargets = nil
}

// UpdateResources applies dynamic texture and retained sprite batch updates.
func (r *Renderer) UpdateResources(updates runtime.FrameUpdates) {
	if r == nil || r.err != nil {
		return
	}
	r.frameRetainedContentBytes = 0
	if err := r.textureResources().updateTextures(updates.Textures, r.textures); err != nil {
		r.recordErr(err)
		return
	}
	if len(updates.SpriteBatches) > 0 {
		if err := r.applySpriteBatchUpdates(updates.SpriteBatches); err != nil {
			r.recordErr(err)
			return
		}
	}
	r.applyTextBatchUpdates(updates.TextBatches)
}

// RetainedBatchMetrics is the retained batch accounting of the last frame.
type RetainedBatchMetrics struct {
	GPUBytes       uint64 // bytes of every registered batch, drawn or not
	ContentBytes   uint64 // bytes uploaded this frame
	SpritesTotal   int
	SpritesVisible int // sprites that survive culling
	LabelsTotal    int
	LabelsVisible  int
	Draws          int
}

// RetainedBatchMetrics returns the accounting of the last rendered frame.
func (r *Renderer) RetainedBatchMetrics() RetainedBatchMetrics {
	var m RetainedBatchMetrics
	for _, batch := range r.spriteBatches {
		m.GPUBytes += uint64(batch.cap + batch.animCap)
		m.SpritesTotal += batch.count
	}
	for _, batch := range r.textBatches {
		m.GPUBytes += uint64(batch.glyphCap + batch.labelCap)
		m.LabelsTotal += len(batch.labels)
	}
	for _, batch := range r.passTextBatches {
		m.GPUBytes += uint64(batch.glyphCap + batch.labelCap)
	}
	m.ContentBytes = r.frameRetainedContentBytes
	m.SpritesVisible = r.frameVisibleSprites
	m.LabelsVisible = r.frameVisibleLabels
	m.Draws = r.frameRetainedDraws
	return m
}

// Render draws one frame. Errors are retained for Err because FrameRenderer
// cannot return them to the host loop.
func (r *Renderer) Render(frame runtime.Frame) {
	if r == nil {
		return
	}
	if r.timeCPU {
		r.cpuFrame = CPUFrameTiming{}
		r.cpuPhasesSet = false
		r.presentWait = 0
	}
	if r.err != nil || r.device == nil || r.device.Config == nil {
		return
	}
	width, height := int(r.device.Config.Width), int(r.device.Config.Height)
	if width <= 0 || height <= 0 {
		return
	}
	r.renderPasses(frame, width, height)
}

type passPlan struct {
	camera       render.Camera
	layerCameras []tess.LayerCamera
	extra        bool
	target       render.TextureID
	width        int
	height       int
}

// preparedFrame is a frame with its streams uploaded, ready to encode to a view.
type preparedFrame struct {
	runs           []tess.StreamRun
	uniformOffsets []uint32
	plans          []passPlan
	base           frameplan.Pass
}

// prepareFrame builds and uploads the frame. It records a failure and returns false.
func (r *Renderer) prepareFrame(frame runtime.Frame, width, height int) (preparedFrame, bool) {
	var phaseStart time.Time
	if r.timeCPU {
		phaseStart = time.Now()
	}
	passes := r.resolveFramePasses(frame, width, height)

	r.tess.SetSpriteArray(r.spriteArrayEnabled)
	oldFrames := r.tessPassFrames
	if cap(r.tessPassFrames) < len(passes) {
		r.tessPassFrames = make([]tess.Frame, len(passes))
	} else {
		r.tessPassFrames = r.tessPassFrames[:len(passes)]
	}
	frames := r.tessPassFrames
	if len(frames) < len(oldFrames) {
		clear(oldFrames[len(frames):])
	}
	if cap(r.passTextIDs) < len(passes) {
		r.passTextIDs = append(r.passTextIDs[:cap(r.passTextIDs)], make([][]render.TextBatchID, len(passes)-cap(r.passTextIDs))...)
	}
	r.passTextIDs = r.passTextIDs[:len(passes)]
	var base frameplan.Pass
	for i, pass := range passes {
		if pass.Base {
			base = pass
		}
		passWidth, passHeight := pass.Width, pass.Height
		frames[i] = tess.Frame{Camera: pass.Camera, Commands: pass.Commands, Width: passWidth, Height: passHeight}
		r.passTextIDs[i] = tess.CollectTextBatchIDs(r.passTextIDs[i], pass.Commands)
		r.prepTextBatches(r.passTextIDs[i], pass.Camera, passWidth, passHeight)
	}
	built := r.tess.BuildPasses(frames, width, height, r.fontProvider, r.texSizes)
	if err := r.preparePassTextBatches(passes, built); err != nil {
		r.recordErr(err)
		return preparedFrame{}, false
	}
	oldPlans := r.passPlans
	if cap(r.passPlans) < len(built) {
		r.passPlans = make([]passPlan, len(built))
	} else {
		r.passPlans = r.passPlans[:len(built)]
	}
	plans := r.passPlans
	if len(plans) < len(oldPlans) {
		clear(oldPlans[len(plans):])
	}
	for i, builtPass := range built {
		plans[i] = passPlan{
			camera:       builtPass.Camera,
			layerCameras: tess.LayerCameras(builtPass.Camera, builtPass.Runs),
			extra:        !passes[i].Base,
			target:       passes[i].Target,
			width:        builtPass.Width,
			height:       builtPass.Height,
		}
	}
	runs := r.tess.Runs()
	if r.timeCPU {
		r.cpuTess = time.Since(phaseStart)
		phaseStart = time.Now()
	}
	r.resolveSpriteBatchRuns(runs, plans)
	r.resolveTextBatchRuns(runs, plans)
	uniformOffsets, err := r.prepareSpriteUniformsForPasses(runs, plans)
	if err != nil {
		r.recordErr(err)
		return preparedFrame{}, false
	}
	if err := r.prepareSpriteBatchAnimUniforms(runs, plans); err != nil {
		r.recordErr(err)
		return preparedFrame{}, false
	}
	solid, textured := r.tess.Streams()
	sprites := r.tess.SpriteStream()
	textGlyphs := r.tess.TextGlyphStream()
	textLabels := r.tess.TextLabelStream()
	if err := r.uploadStreams(solid, textured, sprites, textGlyphs, textLabels); err != nil {
		r.recordErr(err)
		return preparedFrame{}, false
	}
	r.uploadSlug()
	if err := r.prepareMeshes(frame, runs, plans, width, height); err != nil {
		r.recordErr(err)
		return preparedFrame{}, false
	}
	if r.timeCPU {
		r.cpuUpload = time.Since(phaseStart)
	}
	if err := r.ensureMSAATarget(width, height); err != nil {
		r.recordErr(err)
		return preparedFrame{}, false
	}
	return preparedFrame{runs: runs, uniformOffsets: uniformOffsets, plans: plans, base: base}, true
}

// encodeFrame encodes and submits the frame to view.
func (r *Renderer) encodeFrame(f preparedFrame, view *wgpu.TextureView, width, height int) error {
	if f.base.HasPost && !r.postDisabled {
		err := r.encodePostFramePasses(f.runs, f.uniformOffsets, f.plans, view, f.base.Camera, f.base.Post, width, height)
		if err == nil {
			return nil
		}
		r.disablePost(err)
	}
	return r.encodeFramePasses(f.runs, f.uniformOffsets, f.plans, view, width, height)
}

func (r *Renderer) renderPasses(frame runtime.Frame, width, height int) {
	defer r.slug.endFrame()
	prepared, ok := r.prepareFrame(frame, width, height)
	if !ok {
		return
	}
	var phaseStart time.Time
	surfaceView := r.device.OffscreenView
	if surfaceView == nil {
		var acquireStart time.Time
		if r.timeCPU {
			acquireStart = time.Now()
		}
		surfaceTexture, err := r.device.Surface.TryGetCurrentTexture()
		if r.timeCPU {
			r.cpuFrame.acquireWait = time.Since(acquireStart)
			r.presentWait = r.cpuFrame.acquireWait
		}
		if err != nil {
			r.recordErr(fmt.Errorf("acquire surface texture: %w", err))
			return
		}
		if surfaceTexture.Texture != nil {
			defer surfaceTexture.Texture.Release()
		}
		switch decideSurfaceStatus(surfaceTexture.Status) {
		case actionSkip:
			return
		case actionReconfigure:
			r.device.Configure(width, height)
			return
		case actionFatal:
			r.recordErr(fmt.Errorf("acquire surface texture: %s", surfaceTexture.Status))
			return
		case actionRender:
			if surfaceTexture.Texture == nil {
				r.recordErr(errors.New("acquire surface texture: success status without texture"))
				return
			}
		}
		surfaceView, err = surfaceTexture.Texture.TryCreateView(nil)
		if err != nil {
			r.recordErr(fmt.Errorf("create surface texture view: %w", err))
			return
		}
		defer surfaceView.Release()
	}
	if r.timeCPU {
		phaseStart = time.Now()
	}
	if err := r.encodeFrame(prepared, surfaceView, width, height); err != nil {
		r.recordErr(err)
		return
	}
	if r.timeCPU {
		r.cpuFrame.cpuEndAt = time.Now()
		r.cpuEncode = r.cpuFrame.cpuEndAt.Sub(phaseStart)
		r.cpuPhasesSet = true
		r.cpuFrame.Valid = !r.cpuFrame.submittedAt.IsZero()
		phaseStart = r.cpuFrame.cpuEndAt
	}
	if r.device.OffscreenView == nil {
		r.device.Surface.Present()
	}
	if r.timeCPU {
		r.presentWait += time.Since(phaseStart)
	}
	r.presentedFrame = true
	if r.particles != nil {
		r.particles.endFrame()
	}
}

func (r *Renderer) resolveFramePasses(frame runtime.Frame, width, height int) []frameplan.Pass {
	planned, diagnostics := r.planner.Plan(frameplan.Input{
		Camera: frame.Camera, Commands: frame.Commands, Passes: frame.Passes,
		SurfaceW: width, SurfaceH: height,
		Targets: func(id render.TextureID) (frameplan.TargetInfo, bool) {
			decl, ok := r.manifest.TextureDecl(id)
			return frameplan.TargetInfo{W: decl.W, H: decl.H, Dynamic: decl.Dynamic}, ok
		},
	})
	for _, diag := range diagnostics {
		r.logPassDiagnostic(diag)
	}

	passes := planned[:0]
	for _, pass := range planned {
		if pass.Target != 0 {
			if err := r.activateRenderTarget(pass.Target); err != nil {
				r.diagnostics.Log(r.log, slog.LevelWarn,
					diagnostic.Key{Code: frameplan.CodeTargetUnavailable, ID: uint64(pass.Target)},
					"renderer: pass target activation failed; pass skipped", "target", pass.Target, "error", err)
				continue
			}
		}
		passes = append(passes, pass)
	}
	return passes
}

func (r *Renderer) logPassDiagnostic(diag frameplan.Diagnostic) {
	r.diagnostics.Log(r.log, slog.LevelWarn,
		diagnostic.Key{Code: diag.Code, ID: uint64(diag.Target)},
		"renderer: "+diag.Message(), "target", diag.Target)
}

// HasPresentedFrame reports if a frame reached the surface.
func (r *Renderer) HasPresentedFrame() bool {
	return r != nil && r.presentedFrame
}

// SetCPUTiming enables CPU-side phase instrumentation.
func (r *Renderer) SetCPUTiming(enabled bool) {
	if r != nil {
		r.timeCPU = enabled
	}
}

// SetGPUTiming enables per-pass timestamp sampling. It only has an effect when
// the device was created with the timestamp-query feature, which NewRenderer
// requests from its own wantGPUTiming argument — the feature has to be asked
// for at device creation, so this cannot turn timing on after the fact.
func (r *Renderer) SetGPUTiming(enabled bool) {
	if r != nil {
		r.timeGPU = enabled && r.timing != nil
	}
}

// ParticleGPUTimings reports the most recent timestamp-query sample: the
// particle emit pass, the simulate pass (including the pass boundary before
// it) and the render interval. Frames without particle commands still sample
// the render pass and report zero for the compute stages. ok is false until
// the first sample resolves, and always on devices without timestamp-query.
func (r *Renderer) ParticleGPUTimings() (prepare, simulate, render time.Duration, ok bool) {
	if r == nil || !r.timeGPU {
		return 0, 0, 0, false
	}
	return r.timing.timings()
}

// PresentWaitDuration reports how long the last frame blocked on the
// presentation queue: surface acquire plus present. With vsync that is the
// vblank wait — idle time, not CPU work. ok is false while CPU timing is
// disabled, meaning no measurement was taken.
func (r *Renderer) PresentWaitDuration() (time.Duration, bool) {
	if r == nil {
		return 0, false
	}
	return r.presentWait, r.timeCPU && r.cpuFrame.Valid
}

// FrameCPUTiming reports the boundaries of the most recently submitted frame.
// It stays invalid for a skipped/reconfigured surface so callers never reuse a
// previous frame's submission timestamp.
func (r *Renderer) FrameCPUTiming() CPUFrameTiming {
	if r == nil || !r.timeCPU {
		return CPUFrameTiming{}
	}
	return r.cpuFrame
}

// AdapterIDs returns the PCI vendor and device IDs of the adapter the
// renderer selected, for the OS probes that need to find the same GPU.
func (r *Renderer) AdapterIDs() (vendor, device uint32) {
	if r == nil || r.device == nil {
		return 0, 0
	}
	return r.device.VendorID, r.device.DeviceID
}

// RenderCPUTimings reports CPU-side wall times for tessellation, upload and
// command encoding. These values exclude GPU execution time.
func (r *Renderer) RenderCPUTimings() (time.Duration, time.Duration, time.Duration, bool) {
	if r == nil {
		return 0, 0, 0, false
	}
	return r.cpuTess, r.cpuUpload, r.cpuEncode, r.cpuPhasesSet
}

// ParticleGPUBufferBytes reports resident particle buffer allocations. A nil
// particle renderer means this metric is unavailable.
func (r *Renderer) ParticleGPUBufferBytes() (uint64, bool) {
	if r == nil || r.particles == nil {
		return 0, false
	}
	return r.particles.bufferBytes(), true
}

// Resize updates the surface from physical framebuffer dimensions.
func (r *Renderer) Resize(fbW, fbH int) {
	if r == nil || r.err != nil {
		return
	}
	r.device.Configure(fbW, fbH)
}

// Err returns the first render failure observed by the renderer.
func (r *Renderer) Err() error {
	if r == nil {
		return nil
	}
	return r.err
}

// Close releases GPU resources and is safe to call more than once.
func (r *Renderer) Close() {
	if r == nil {
		return
	}
	for _, atlas := range r.textAtlases {
		atlas.release()
	}
	r.textAtlases = nil
	if r.particles != nil {
		r.particles.close()
		r.particles = nil
	}
	for id, batch := range r.spriteBatches {
		batch.release()
		delete(r.spriteBatches, id)
	}
	r.spriteBatches = nil
	for _, batch := range r.textBatches {
		batch.release()
	}
	r.textBatches = nil
	for _, batch := range r.passTextBatches {
		batch.release()
	}
	r.passTextBatches = nil
	for _, texture := range r.textures {
		texture.release()
	}
	r.textures = nil
	r.missingTexture.release()
	r.missingTexture = gpuTexture{}
	if r.spriteArrayBindGroup != nil {
		r.spriteArrayBindGroup.Release()
		r.spriteArrayBindGroup = nil
	}
	r.spriteArray.release()
	if r.timing != nil {
		r.timing.release()
		r.timing = nil
	}
	r.meshes.release()
	r.releaseParticleTargets()
	if r.compositeLayout != nil {
		r.compositeLayout.Release()
		r.compositeLayout = nil
	}
	releasePipeline(&r.compositePipeline)
	releaseSampler(&r.compositeSampler)
	releaseTextureView(&r.msaaView)
	releaseTexture(&r.msaaTexture)
	releaseBuffer(&r.solidBuffer)
	releaseBuffer(&r.texBuffer)
	releaseBuffer(&r.spriteBuffer)
	releaseBuffer(&r.textGlyphBuffer)
	releaseBuffer(&r.textLabelBuffer)
	releaseBuffer(&r.spriteUniform)
	releaseBuffer(&r.batchAnimUniform)
	releasePipeline(&r.solidPipeline)
	releasePipeline(&r.texturedPipeline)
	releasePipeline(&r.spritePipeline)
	releasePipeline(&r.textGlyphPipeline)
	releasePipeline(&r.solidAddPipeline)
	releasePipeline(&r.texturedAddPipeline)
	releasePipeline(&r.spriteAddPipeline)
	releasePipeline(&r.textGlyphAddPipeline)
	releasePipeline(&r.targetSolidPipeline)
	releasePipeline(&r.targetTexturedPipeline)
	releasePipeline(&r.targetSpritePipeline)
	releasePipeline(&r.targetTextGlyphPipeline)
	releasePipeline(&r.targetSolidAddPipeline)
	releasePipeline(&r.targetTexturedAddPipeline)
	releasePipeline(&r.targetSpriteAddPipeline)
	r.slug.release()
	releasePipeline(&r.targetTextGlyphAddPipeline)
	releasePipeline(&r.spriteBatchAnimPipeline)
	releasePipeline(&r.targetSpriteBatchAnimPipeline)
	releasePipeline(&r.spriteArrayPipeline)
	releasePipeline(&r.spriteArrayAddPipeline)
	releasePipeline(&r.spriteBatchAnimArrayPipeline)
	releasePipeline(&r.targetSpriteArrayPipeline)
	releasePipeline(&r.targetSpriteArrayAddPipeline)
	releasePipeline(&r.targetSpriteBatchAnimArrayPipeline)
	releasePipeline(&r.mipPipeline)
	releasePipelineLayout(&r.spriteBatchAnimPipelineLayout)
	releasePipelineLayout(&r.spritePipelineLayout)
	releasePipelineLayout(&r.textGlyphPipelineLayout)
	releasePipelineLayout(&r.spriteBatchAnimArrayPipelineLayout)
	releasePipelineLayout(&r.spriteArrayPipelineLayout)
	for _, pipeline := range r.postPipelines {
		releasePipeline(&pipeline)
	}
	r.postPipelines = nil
	for index := range r.postUniforms {
		releaseBuffer(&r.postUniforms[index])
	}
	r.postUniforms = nil
	r.releasePostBindGroups()
	r.releasePostTarget(&r.postSceneA)
	r.releasePostTarget(&r.postSceneB)
	for index := range r.postBloom {
		r.releasePostTarget(&r.postBloom[index])
	}
	r.postBloom = nil
	releaseSampler(&r.postSampler)

	releaseSampler(&r.textureSampler)
	releaseSampler(&r.mipSampler)
	if r.device != nil {
		r.device.Destroy()
		r.device = nil
	}
}

func (r *Renderer) createPipelines() error {
	var err error
	if r.spritePipelineLayout, err = r.createSpritePipelineLayout(wgpu.TextureViewDimension2D); err != nil {
		return err
	}
	if r.spriteBatchAnimPipelineLayout, err = r.createSpriteBatchAnimPipelineLayout(wgpu.TextureViewDimension2D); err != nil {
		return err
	}
	if r.textGlyphPipelineLayout, err = r.createTextGlyphPipelineLayout(); err != nil {
		return err
	}
	if r.solidPipeline, err = r.createPipeline(
		"solid",
		shaders.SolidWGSL,
		r.device.Config.Format,
		r.msaaSamples,
		solidVertexLayout(),
		alphaBlend(),
		nil,
	); err != nil {
		return err
	}

	if r.texturedPipeline, err = r.createPipeline(
		"textured",
		shaders.TexturedWGSL,
		r.device.Config.Format,
		r.msaaSamples,
		texturedVertexLayout(),
		premultipliedBlend(),
		nil,
	); err != nil {
		return err
	}

	if r.spritePipeline, err = r.createPipeline(
		"sprite",
		shaders.SpriteWGSL,
		r.device.Config.Format,
		r.msaaSamples,
		nil,
		premultipliedBlend(),
		r.spritePipelineLayout,
	); err != nil {
		return err
	}

	if r.spriteBatchAnimPipeline, err = r.createPipeline(
		"sprite batch animated",
		shaders.SpriteBatchAnimWGSL,
		r.device.Config.Format,
		r.msaaSamples,
		nil,
		premultipliedBlend(),
		r.spriteBatchAnimPipelineLayout,
	); err != nil {
		return err
	}

	if r.textGlyphPipeline, err = r.createPipeline(
		"text glyph",
		shaders.TextGlyphWGSL,
		r.device.Config.Format,
		r.msaaSamples,
		nil,
		alphaBlend(),
		r.textGlyphPipelineLayout,
	); err != nil {
		return err
	}

	if r.solidAddPipeline, err = r.createPipeline(
		"solid additive",
		shaders.SolidWGSL,
		r.device.Config.Format,
		r.msaaSamples,
		solidVertexLayout(),
		additiveStraightBlend(),
		nil,
	); err != nil {
		return err
	}

	if r.texturedAddPipeline, err = r.createPipeline(
		"textured additive",
		shaders.TexturedWGSL,
		r.device.Config.Format,
		r.msaaSamples,
		texturedVertexLayout(),
		additiveBlend(),
		nil,
	); err != nil {
		return err
	}

	if r.spriteAddPipeline, err = r.createPipeline(
		"sprite additive",
		shaders.SpriteWGSL,
		r.device.Config.Format,
		r.msaaSamples,
		nil,
		additiveBlend(),
		r.spritePipelineLayout,
	); err != nil {
		return err
	}

	if r.textGlyphAddPipeline, err = r.createPipeline(
		"text glyph additive",
		shaders.TextGlyphWGSL,
		r.device.Config.Format,
		r.msaaSamples,
		nil,
		additiveStraightBlend(),
		r.textGlyphPipelineLayout,
	); err != nil {
		return err
	}

	if manifestHasDynamicTextures(r.manifest) {
		if err := r.createTargetPipelines(); err != nil {
			return err
		}
	}

	r.mipPipeline, err = r.createPipeline("mipmap", shaders.MipmapWGSL, wgpu.TextureFormatRGBA8Unorm, 1, nil, nil, nil)
	return err
}

func (r *Renderer) createTargetPipelines() error {
	var err error
	format := wgpu.TextureFormatRGBA8Unorm
	if r.targetSolidPipeline, err = r.createPipeline("target solid", shaders.SolidWGSL, format, 1, solidVertexLayout(), alphaBlend(), nil); err != nil {
		return err
	}
	if r.targetTexturedPipeline, err = r.createPipeline("target textured", shaders.TexturedWGSL, format, 1, texturedVertexLayout(), premultipliedBlend(), nil); err != nil {
		return err
	}
	if r.targetSpritePipeline, err = r.createPipeline("target sprite", shaders.SpriteWGSL, format, 1, nil, premultipliedBlend(), r.spritePipelineLayout); err != nil {
		return err
	}
	if r.targetSpriteBatchAnimPipeline, err = r.createPipeline("target sprite batch animated", shaders.SpriteBatchAnimWGSL, format, 1, nil, premultipliedBlend(), r.spriteBatchAnimPipelineLayout); err != nil {
		return err
	}
	if r.targetTextGlyphPipeline, err = r.createPipeline("target text glyph", shaders.TextGlyphWGSL, format, 1, nil, alphaBlend(), r.textGlyphPipelineLayout); err != nil {
		return err
	}
	if r.targetSolidAddPipeline, err = r.createPipeline("target solid additive", shaders.SolidWGSL, format, 1, solidVertexLayout(), additiveStraightBlend(), nil); err != nil {
		return err
	}
	if r.targetTexturedAddPipeline, err = r.createPipeline("target textured additive", shaders.TexturedWGSL, format, 1, texturedVertexLayout(), additiveBlend(), nil); err != nil {
		return err
	}
	if r.targetSpriteAddPipeline, err = r.createPipeline("target sprite additive", shaders.SpriteWGSL, format, 1, nil, additiveBlend(), r.spritePipelineLayout); err != nil {
		return err
	}
	r.targetTextGlyphAddPipeline, err = r.createPipeline("target text glyph additive", shaders.TextGlyphWGSL, format, 1, nil, additiveStraightBlend(), r.textGlyphPipelineLayout)
	return err
}

// createSpriteArrayPipelines builds the 2d-array variants. It runs after the
// texture upload because only the texture plan knows that they are necessary.
func (r *Renderer) createSpriteArrayPipelines() error {
	var err error
	if r.spriteArrayPipelineLayout, err = r.createSpritePipelineLayout(wgpu.TextureViewDimension2DArray); err != nil {
		return err
	}
	if r.spriteBatchAnimArrayPipelineLayout, err = r.createSpriteBatchAnimPipelineLayout(wgpu.TextureViewDimension2DArray); err != nil {
		return err
	}
	format := r.device.Config.Format
	if r.spriteArrayPipeline, err = r.createPipeline("sprite array", shaders.SpriteArrayWGSL, format, r.msaaSamples, nil, premultipliedBlend(), r.spriteArrayPipelineLayout); err != nil {
		return err
	}
	if r.spriteArrayAddPipeline, err = r.createPipeline("sprite array additive", shaders.SpriteArrayWGSL, format, r.msaaSamples, nil, additiveBlend(), r.spriteArrayPipelineLayout); err != nil {
		return err
	}
	if r.spriteBatchAnimArrayPipeline, err = r.createPipeline("sprite batch animated array", shaders.SpriteBatchAnimArrayWGSL, format, r.msaaSamples, nil, premultipliedBlend(), r.spriteBatchAnimArrayPipelineLayout); err != nil {
		return err
	}
	if !manifestHasDynamicTextures(r.manifest) {
		return nil
	}
	format = wgpu.TextureFormatRGBA8Unorm
	if r.targetSpriteArrayPipeline, err = r.createPipeline("target sprite array", shaders.SpriteArrayWGSL, format, 1, nil, premultipliedBlend(), r.spriteArrayPipelineLayout); err != nil {
		return err
	}
	if r.targetSpriteArrayAddPipeline, err = r.createPipeline("target sprite array additive", shaders.SpriteArrayWGSL, format, 1, nil, additiveBlend(), r.spriteArrayPipelineLayout); err != nil {
		return err
	}
	r.targetSpriteBatchAnimArrayPipeline, err = r.createPipeline("target sprite batch animated array", shaders.SpriteBatchAnimArrayWGSL, format, 1, nil, premultipliedBlend(), r.spriteBatchAnimArrayPipelineLayout)
	return err
}

func manifestHasDynamicTextures(manifest asset.Manifest) bool {
	for _, texture := range manifest.Textures() {
		if texture.Dynamic {
			return true
		}
	}
	return false
}

func (r *Renderer) createSpritePipelineLayout(dimension wgpu.TextureViewDimension) (*wgpu.PipelineLayout, error) {
	layout, err := r.device.Device.TryCreateBindGroupLayout(&wgpu.BindGroupLayoutDescriptor{
		Entries: []wgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: wgpu.ShaderStageFragment, Texture: wgpu.TextureBindingLayout{
				SampleType: wgpu.TextureSampleTypeFloat, ViewDimension: dimension,
			}},
			{Binding: 1, Visibility: wgpu.ShaderStageFragment, Sampler: wgpu.SamplerBindingLayout{
				Type: wgpu.SamplerBindingTypeFiltering,
			}},
			{Binding: 2, Visibility: wgpu.ShaderStageVertex, Buffer: wgpu.BufferBindingLayout{
				Type: wgpu.BufferBindingTypeReadOnlyStorage,
			}},
			{Binding: 3, Visibility: wgpu.ShaderStageVertex, Buffer: wgpu.BufferBindingLayout{
				Type: wgpu.BufferBindingTypeUniform, HasDynamicOffset: true, MinBindingSize: tess.SpriteUniformSize,
			}},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create sprite bind group layout: %w", err)
	}
	pipelineLayout, err := r.device.Device.TryCreatePipelineLayout(&wgpu.PipelineLayoutDescriptor{
		BindGroupLayouts: []*wgpu.BindGroupLayout{layout},
	})
	layout.Release()
	if err != nil {
		return nil, fmt.Errorf("create sprite pipeline layout: %w", err)
	}
	return pipelineLayout, nil
}

func (r *Renderer) createSpriteBatchAnimPipelineLayout(dimension wgpu.TextureViewDimension) (*wgpu.PipelineLayout, error) {
	layout, err := r.device.Device.TryCreateBindGroupLayout(&wgpu.BindGroupLayoutDescriptor{
		Entries: []wgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: wgpu.ShaderStageFragment, Texture: wgpu.TextureBindingLayout{
				SampleType: wgpu.TextureSampleTypeFloat, ViewDimension: dimension,
			}},
			{Binding: 1, Visibility: wgpu.ShaderStageFragment, Sampler: wgpu.SamplerBindingLayout{
				Type: wgpu.SamplerBindingTypeFiltering,
			}},
			{Binding: 2, Visibility: wgpu.ShaderStageVertex, Buffer: wgpu.BufferBindingLayout{
				Type: wgpu.BufferBindingTypeReadOnlyStorage,
			}},
			{Binding: 3, Visibility: wgpu.ShaderStageVertex, Buffer: wgpu.BufferBindingLayout{
				Type: wgpu.BufferBindingTypeUniform, HasDynamicOffset: true, MinBindingSize: tess.SpriteBatchAnimUniformSize,
			}},
			{Binding: 4, Visibility: wgpu.ShaderStageVertex, Buffer: wgpu.BufferBindingLayout{
				Type: wgpu.BufferBindingTypeReadOnlyStorage,
			}},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create sprite batch anim bind group layout: %w", err)
	}
	pipelineLayout, err := r.device.Device.TryCreatePipelineLayout(&wgpu.PipelineLayoutDescriptor{
		BindGroupLayouts: []*wgpu.BindGroupLayout{layout},
	})
	layout.Release()
	if err != nil {
		return nil, fmt.Errorf("create sprite batch anim pipeline layout: %w", err)
	}
	return pipelineLayout, nil
}

func (r *Renderer) createTextGlyphPipelineLayout() (*wgpu.PipelineLayout, error) {
	layout, err := r.device.Device.TryCreateBindGroupLayout(&wgpu.BindGroupLayoutDescriptor{
		Entries: []wgpu.BindGroupLayoutEntry{
			{Binding: 0, Visibility: wgpu.ShaderStageFragment, Texture: wgpu.TextureBindingLayout{
				SampleType: wgpu.TextureSampleTypeFloat, ViewDimension: wgpu.TextureViewDimension2D,
			}},
			{Binding: 1, Visibility: wgpu.ShaderStageFragment, Sampler: wgpu.SamplerBindingLayout{
				Type: wgpu.SamplerBindingTypeFiltering,
			}},
			{Binding: 2, Visibility: wgpu.ShaderStageVertex, Buffer: wgpu.BufferBindingLayout{
				Type: wgpu.BufferBindingTypeReadOnlyStorage,
			}},
			{Binding: 3, Visibility: wgpu.ShaderStageVertex, Buffer: wgpu.BufferBindingLayout{
				Type: wgpu.BufferBindingTypeReadOnlyStorage,
			}},
			{Binding: 4, Visibility: wgpu.ShaderStageVertex, Buffer: wgpu.BufferBindingLayout{
				Type: wgpu.BufferBindingTypeReadOnlyStorage,
			}},
			{Binding: 5, Visibility: wgpu.ShaderStageVertex, Buffer: wgpu.BufferBindingLayout{
				Type: wgpu.BufferBindingTypeUniform, HasDynamicOffset: true, MinBindingSize: tess.SpriteUniformSize,
			}},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create text bind group layout: %w", err)
	}
	pipelineLayout, err := r.device.Device.TryCreatePipelineLayout(&wgpu.PipelineLayoutDescriptor{
		BindGroupLayouts: []*wgpu.BindGroupLayout{layout},
	})
	layout.Release()
	if err != nil {
		return nil, fmt.Errorf("create text pipeline layout: %w", err)
	}
	return pipelineLayout, nil
}

func (r *Renderer) createPipeline(
	label, source string,
	format wgpu.TextureFormat,
	samples uint32,
	buffers []wgpu.VertexBufferLayout,
	blend *wgpu.BlendState,
	layout *wgpu.PipelineLayout,
) (*wgpu.RenderPipeline, error) {
	return r.createPipelineEntry(label, source, "fs_main", format, samples, buffers, blend, layout)
}

func (r *Renderer) createPipelineEntry(
	label, source, fragmentEntry string,
	format wgpu.TextureFormat,
	samples uint32,
	buffers []wgpu.VertexBufferLayout,
	blend *wgpu.BlendState,
	layout *wgpu.PipelineLayout,
) (*wgpu.RenderPipeline, error) {
	module, err := r.device.Device.TryCreateShaderModule(&wgpu.ShaderModuleDescriptor{
		Label:      "Arasy " + label + " shader",
		WGSLSource: &wgpu.ShaderSourceWGSL{Code: source},
	})
	if err != nil {
		return nil, fmt.Errorf("create %s shader: %w", label, err)
	}
	defer module.Release()
	pipeline, err := r.device.Device.TryCreateRenderPipeline(&wgpu.RenderPipelineDescriptor{
		Label:       "Arasy " + label + " pipeline",
		Layout:      layout,
		Vertex:      wgpu.VertexState{Module: module, EntryPoint: "vs_main", Buffers: buffers},
		Primitive:   wgpu.PrimitiveState{Topology: wgpu.PrimitiveTopologyTriangleList},
		Multisample: wgpu.MultisampleState{Count: samples, Mask: ^uint32(0)},
		Fragment: &wgpu.FragmentState{Module: module, EntryPoint: fragmentEntry, Targets: []wgpu.ColorTargetState{{
			Format: format, Blend: blend, WriteMask: wgpu.ColorWriteMaskAll,
		}}},
	})
	if err != nil {
		return nil, fmt.Errorf("create %s pipeline: %w", label, err)
	}
	return pipeline, nil
}

func (r *Renderer) createSamplers() error {
	textureDesc := textureSamplerDescriptor()

	var err error
	r.textureSampler, err = r.device.Device.TryCreateSampler(&textureDesc)
	if err != nil {
		return fmt.Errorf("create texture sampler: %w", err)
	}
	mipDesc := mipSamplerDescriptor()

	r.mipSampler, err = r.device.Device.TryCreateSampler(&mipDesc)
	if err != nil {
		return fmt.Errorf("create mip sampler: %w", err)
	}
	return nil
}

func (r *Renderer) createBuffers() error {
	var err error
	if r.solidBuffer, err = r.newBuffer(
		"solid vertices",
		gpubuffer.InitialCapacity,
		wgpu.BufferUsageVertex|wgpu.BufferUsageCopyDst,
	); err != nil {
		return err
	}
	r.solidCap = gpubuffer.InitialCapacity

	if r.texBuffer, err = r.newBuffer(
		"textured vertices",
		gpubuffer.InitialCapacity,
		wgpu.BufferUsageVertex|wgpu.BufferUsageCopyDst,
	); err != nil {
		return err
	}
	r.texCap = gpubuffer.InitialCapacity

	if r.spriteBuffer, err = r.newBuffer(
		"sprite records",
		gpubuffer.InitialCapacity,
		wgpu.BufferUsageStorage|wgpu.BufferUsageCopyDst,
	); err != nil {
		return err
	}
	r.spriteCap = gpubuffer.InitialCapacity

	if r.textGlyphBuffer, err = r.newBuffer(
		"text glyph records",
		gpubuffer.InitialCapacity,
		wgpu.BufferUsageStorage|wgpu.BufferUsageCopyDst,
	); err != nil {
		return err
	}
	r.textGlyphCap = gpubuffer.InitialCapacity

	if r.textLabelBuffer, err = r.newBuffer(
		"text label records",
		gpubuffer.InitialCapacity,
		wgpu.BufferUsageStorage|wgpu.BufferUsageCopyDst,
	); err != nil {
		return err
	}
	r.textLabelCap = gpubuffer.InitialCapacity
	r.spriteUniformSlotSize = uniformSlotSize(tess.SpriteUniformSize, r.device.Device.GetLimits().MinUniformBufferOffsetAlignment)
	r.spriteUniformCap = 64
	if r.spriteUniform, err = r.newBuffer(
		"sprite uniforms",
		r.spriteUniformSlotSize*r.spriteUniformCap,
		wgpu.BufferUsageUniform|wgpu.BufferUsageCopyDst,
	); err != nil {
		return err
	}
	r.batchAnimUniformSlotSize = uniformSlotSize(tess.SpriteBatchAnimUniformSize, r.device.Device.GetLimits().MinUniformBufferOffsetAlignment)
	r.batchAnimUniformCap = 8
	r.batchAnimUniform, err = r.newBuffer(
		"sprite batch anim uniforms",
		r.batchAnimUniformSlotSize*r.batchAnimUniformCap,
		wgpu.BufferUsageUniform|wgpu.BufferUsageCopyDst,
	)
	return err
}

func uniformSlotSize(size int, alignment uint32) int {
	if alignment == 0 {
		return size
	}
	a := int(alignment)
	return (size + a - 1) / a * a
}

func (r *Renderer) ensureSpriteUniformCapacity(required int) error {
	if required <= r.spriteUniformCap {
		return nil
	}
	next := gpubuffer.GrowCapacity(r.spriteUniformCap, required)
	buffer, err := r.newBuffer(
		"sprite uniforms",
		r.spriteUniformSlotSize*next,
		wgpu.BufferUsageUniform|wgpu.BufferUsageCopyDst,
	)
	if err != nil {
		return err
	}
	old := r.spriteUniform
	r.spriteUniform, r.spriteUniformCap = buffer, next
	releaseBuffer(&old)
	if err := r.rebuildSpriteBindGroups(); err != nil {
		return err
	}
	if err := r.rebuildTextGlyphBindGroups(); err != nil {
		return err
	}
	if err := r.rebuildRetainedTextBindGroups(); err != nil {
		return err
	}
	if err := r.rebuildSlugBindGroup(); err != nil {
		return err
	}
	for _, batch := range r.spriteBatches {
		if err := r.rebuildSpriteBatchBindGroups(batch); err != nil {
			return err
		}
	}
	return nil
}

// ensureBatchAnimUniformCapacity grows the animated-batch uniform arena.
// Replacing the buffer invalidates every animated batch bind group that
// references it, so they are rebuilt here.
func (r *Renderer) ensureBatchAnimUniformCapacity(required int) error {
	if required <= r.batchAnimUniformCap {
		return nil
	}
	next := gpubuffer.GrowCapacity(r.batchAnimUniformCap, required)
	buffer, err := r.newBuffer(
		"sprite batch anim uniforms",
		r.batchAnimUniformSlotSize*next,
		wgpu.BufferUsageUniform|wgpu.BufferUsageCopyDst,
	)
	if err != nil {
		return err
	}
	old := r.batchAnimUniform
	r.batchAnimUniform, r.batchAnimUniformCap = buffer, next
	releaseBuffer(&old)
	for _, batch := range r.spriteBatches {
		if !batch.animated {
			continue
		}
		if err := r.rebuildSpriteBatchBindGroups(batch); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) newBuffer(label string, size int, usage wgpu.BufferUsage) (*wgpu.Buffer, error) {
	buffer, err := r.device.Device.TryCreateBuffer(&wgpu.BufferDescriptor{
		Label: "Arasy " + label,
		Size:  uint64(size),
		Usage: usage,
	})
	if err != nil {
		return nil, fmt.Errorf("create %s buffer: %w", label, err)
	}
	return buffer, nil
}

func (r *Renderer) uploadStreams(
	solid, textured, sprites, glyphs, labels []byte,
) error {
	if err := r.ensureBuffers(len(solid), len(textured), len(sprites), len(glyphs), len(labels)); err != nil {
		return err
	}
	for _, upload := range []struct {
		buffer *wgpu.Buffer
		data   []byte
	}{
		{r.solidBuffer, solid},
		{r.texBuffer, textured},
		{r.spriteBuffer, sprites},
		{r.textGlyphBuffer, glyphs},
		{r.textLabelBuffer, labels},
	} {
		if len(upload.data) > 0 {
			if err := r.device.Queue.TryWriteBuffer(upload.buffer, 0, upload.data); err != nil {
				return fmt.Errorf("upload stream: %w", err)
			}
		}
	}
	return nil
}

// noSpriteUniformEntry marks runs that draw without a camera uniform, so
// prepareSpriteUniforms can map entry indices to byte offsets in one pass
// without recomputing run keys.
const noSpriteUniformEntry = ^uint32(0)

// Uniform entries are keyed by the camera data they pack, not by draw run.
// The key logic lives in tess.
type uniformEntry struct {
	key    tess.UniformKey
	offset uint32
}

func uniformEntryIndex(entries []uniformEntry, key tess.UniformKey) int {
	for index, entry := range entries {
		if entry.key == key {
			return index
		}
	}
	return -1
}

func (r *Renderer) prepareSpriteUniformsForPasses(runs []tess.StreamRun, plans []passPlan) ([]uint32, error) {
	if cap(r.spriteUniformOffsets) < len(runs) {
		r.spriteUniformOffsets = make([]uint32, len(runs))
	} else {
		r.spriteUniformOffsets = r.spriteUniformOffsets[:len(runs)]
	}
	offsets := r.spriteUniformOffsets
	r.spriteUniformEntries = r.spriteUniformEntries[:0]
	for index, run := range runs {
		offsets[index] = noSpriteUniformEntry
		plan := plans[run.Pass]
		key, ok := tess.UniformKeyForKind(run.Kind, run.Layer, plan.camera, plan.layerCameras)
		if !ok {
			continue
		}
		key.Pass = run.Pass
		entryIndex := uniformEntryIndex(r.spriteUniformEntries, key)
		if entryIndex < 0 {
			r.spriteUniformEntries = append(r.spriteUniformEntries, uniformEntry{key: key})
			entryIndex = len(r.spriteUniformEntries) - 1
		}
		offsets[index] = uint32(entryIndex)
	}
	if len(r.spriteUniformEntries) == 0 {
		clear(offsets)
		return offsets, nil
	}
	if err := r.ensureSpriteUniformCapacity(len(r.spriteUniformEntries)); err != nil {
		return nil, err
	}
	var packed [tess.SpriteUniformSize]byte
	for entryIndex := range r.spriteUniformEntries {
		entry := &r.spriteUniformEntries[entryIndex]
		plan := plans[entry.key.Pass]
		tess.PackUniform(packed[:], entry.key, plan.camera, plan.layerCameras, plan.width, plan.height)
		offset := uint32(entryIndex * r.spriteUniformSlotSize)
		entry.offset = offset
		if err := r.device.Queue.TryWriteBuffer(r.spriteUniform, uint64(offset), packed[:]); err != nil {
			return nil, fmt.Errorf("upload sprite uniform: %w", err)
		}
	}
	for index := range offsets {
		if offsets[index] == noSpriteUniformEntry {
			offsets[index] = 0
			continue
		}
		offsets[index] = r.spriteUniformEntries[offsets[index]].offset
	}
	return offsets, nil
}

// prepareSpriteBatchAnimUniforms packs one arena slot per animated
// DrawSpriteBatch run: the effective layer camera plus the command's
// animation block. Runs without an animated batch keep offset 0.
func (r *Renderer) prepareSpriteBatchAnimUniforms(runs []tess.StreamRun, plans []passPlan) error {
	if cap(r.batchAnimOffsets) < len(runs) {
		r.batchAnimOffsets = make([]uint32, len(runs))
	} else {
		r.batchAnimOffsets = r.batchAnimOffsets[:len(runs)]
	}
	clear(r.batchAnimOffsets)
	required := 0
	for _, batch := range r.spriteBatchRuns {
		if batch != nil && batch.animated {
			required++
		}
	}
	if required == 0 {
		return nil
	}
	if err := r.ensureBatchAnimUniformCapacity(required); err != nil {
		return err
	}
	slot := 0
	for index, run := range runs {
		batch := r.spriteBatchRuns[index]
		if batch == nil || !batch.animated {
			continue
		}
		plan := plans[run.Pass]
		camera := tess.CameraForLayer(plan.camera, plan.layerCameras, run.Layer)
		tess.PackSpriteBatchAnimUniforms(r.batchAnimScratch[:], camera, plan.width, plan.height, run.SpriteBatch.Animation)
		offset := uint32(slot * r.batchAnimUniformSlotSize)
		if err := r.device.Queue.TryWriteBuffer(r.batchAnimUniform, uint64(offset), r.batchAnimScratch[:]); err != nil {
			return fmt.Errorf("upload sprite batch anim uniform: %w", err)
		}
		r.batchAnimOffsets[index] = offset
		slot++
	}
	return nil
}

func (r *Renderer) ensureBuffers(solid, textured, sprites, glyphs, labels int) error {
	spriteBufferChanged := sprites > r.spriteCap
	textBuffersChanged := glyphs > r.textGlyphCap || labels > r.textLabelCap
	var err error
	if r.solidBuffer, r.solidCap, err = r.growBuffer(
		r.solidBuffer,
		r.solidCap,
		solid,
		"solid vertices",
		wgpu.BufferUsageVertex|wgpu.BufferUsageCopyDst,
	); err != nil {
		return err
	}

	if r.texBuffer, r.texCap, err = r.growBuffer(
		r.texBuffer,
		r.texCap,
		textured,
		"textured vertices",
		wgpu.BufferUsageVertex|wgpu.BufferUsageCopyDst,
	); err != nil {
		return err
	}

	if r.spriteBuffer, r.spriteCap, err = r.growBuffer(
		r.spriteBuffer,
		r.spriteCap,
		sprites,
		"sprite records",
		wgpu.BufferUsageStorage|wgpu.BufferUsageCopyDst,
	); err != nil {
		return err
	}

	if r.textGlyphBuffer, r.textGlyphCap, err = r.growBuffer(
		r.textGlyphBuffer,
		r.textGlyphCap,
		glyphs,
		"text glyph records",
		wgpu.BufferUsageStorage|wgpu.BufferUsageCopyDst,
	); err != nil {
		return err
	}

	if r.textLabelBuffer, r.textLabelCap, err = r.growBuffer(
		r.textLabelBuffer,
		r.textLabelCap,
		labels,
		"text label records",
		wgpu.BufferUsageStorage|wgpu.BufferUsageCopyDst,
	); err != nil {
		return err
	}

	if spriteBufferChanged {
		if err := r.rebuildSpriteBindGroups(); err != nil {
			return err
		}
	}
	if textBuffersChanged {
		return r.rebuildTextGlyphBindGroups()
	}
	return nil
}

func (r *Renderer) growBuffer(
	buffer *wgpu.Buffer,
	current,
	required int,
	label string,
	usage wgpu.BufferUsage,
) (*wgpu.Buffer, int, error) {
	if required <= current {
		return buffer, current, nil
	}
	next := gpubuffer.GrowCapacity(current, required)
	replacement, err := r.newBuffer(label, next, usage)
	if err != nil {
		return nil, 0, err
	}
	releaseBuffer(&buffer)
	return replacement, next, nil
}

func (r *Renderer) rebuildSpriteBindGroups() error {
	if r.spriteArrayEnabled {
		return r.rebuildSpriteArrayBindGroup()
	}
	layout := r.spritePipeline.GetBindGroupLayout(0)
	defer layout.Release()
	for i := range r.textures {
		texture := &r.textures[i]
		view := textureSampleView(*texture)
		if view == nil {
			continue
		}
		if texture.spriteBindGroup != nil {
			texture.spriteBindGroup.Release()
		}
		bindGroup, err := r.device.Device.TryCreateBindGroup(&wgpu.BindGroupDescriptor{
			Label:  "Arasy sprite bind group",
			Layout: layout,
			Entries: []wgpu.BindGroupEntry{
				{Binding: 0, TextureView: view},
				{Binding: 1, Sampler: r.textureSampler},
				{Binding: 2, Buffer: r.spriteBuffer, Size: wgpu.WholeSize},
				{Binding: 3, Buffer: r.spriteUniform, Size: tess.SpriteUniformSize},
			},
		})
		if err != nil {
			return fmt.Errorf("create sprite bind group: %w", err)
		}
		texture.spriteBindGroup = bindGroup
	}
	return nil
}

func (r *Renderer) rebuildSpriteArrayBindGroup() error {
	layout := r.spriteArrayPipeline.GetBindGroupLayout(0)
	defer layout.Release()
	bindGroup, err := r.device.Device.TryCreateBindGroup(&wgpu.BindGroupDescriptor{
		Label:  "Arasy sprite array bind group",
		Layout: layout,
		Entries: []wgpu.BindGroupEntry{
			{Binding: 0, TextureView: r.spriteArray.view},
			{Binding: 1, Sampler: r.textureSampler},
			{Binding: 2, Buffer: r.spriteBuffer, Size: wgpu.WholeSize},
			{Binding: 3, Buffer: r.spriteUniform, Size: tess.SpriteUniformSize},
		},
	})
	if err != nil {
		return fmt.Errorf("create sprite array bind group: %w", err)
	}
	if r.spriteArrayBindGroup != nil {
		r.spriteArrayBindGroup.Release()
	}
	r.spriteArrayBindGroup = bindGroup
	return nil
}

func (r *Renderer) activateRenderTarget(id render.TextureID) error {
	if id == 0 || int(id) >= len(r.textures) {
		return fmt.Errorf("texture %d is unavailable", id)
	}
	texture := &r.textures[id]
	if texture.rtt {
		return nil
	}
	if texture.dynamic && texture.arrayLayer >= 0 {
		return r.activateLayerTarget(id, texture)
	}
	if !texture.dynamic || texture.targetView == nil {
		return fmt.Errorf("texture %d has no dynamic target view", id)
	}
	baseLayout := r.texturedPipeline.GetBindGroupLayout(0)
	defer baseLayout.Release()
	targetLayout := r.targetTexturedPipeline.GetBindGroupLayout(0)
	defer targetLayout.Release()
	base, err := r.device.Device.TryCreateBindGroup(&wgpu.BindGroupDescriptor{
		Label: "Arasy RTT texture bind group", Layout: baseLayout,
		Entries: []wgpu.BindGroupEntry{{Binding: 0, TextureView: texture.targetView}, {Binding: 1, Sampler: r.textureSampler}},
	})
	if err != nil {
		return err
	}
	target, err := r.device.Device.TryCreateBindGroup(&wgpu.BindGroupDescriptor{
		Label: "Arasy RTT target bind group", Layout: targetLayout,
		Entries: []wgpu.BindGroupEntry{{Binding: 0, TextureView: texture.targetView}, {Binding: 1, Sampler: r.textureSampler}},
	})
	if err != nil {
		base.Release()
		return err
	}
	texture.bindGroup.Release()
	texture.targetBindGroup.Release()
	texture.bindGroup, texture.targetBindGroup, texture.rtt = base, target, true
	if err := r.rebuildSpriteBindGroups(); err != nil {
		return err
	}
	for _, batch := range r.spriteBatches {
		if err := r.rebuildSpriteBatchBindGroups(batch); err != nil {
			return err
		}
	}
	return nil
}

// activateLayerTarget gives an array layer its own single-mip attachment, so a
// target pass never writes a resource that its bind groups sample. The layer
// keeps its views; encodeTargetPass copies the result into it.
func (r *Renderer) activateLayerTarget(id render.TextureID, texture *gpuTexture) error {
	width, height, ok := r.texSizes.Lookup(id)
	if !ok {
		return fmt.Errorf("texture %d has no size", id)
	}
	target, err := r.device.Device.TryCreateTexture(&wgpu.TextureDescriptor{
		Label:         "Arasy sprite array layer target",
		Usage:         wgpu.TextureUsageTextureBinding | wgpu.TextureUsageCopySrc | wgpu.TextureUsageCopyDst | wgpu.TextureUsageRenderAttachment,
		Dimension:     wgpu.TextureDimension2D,
		Size:          wgpu.Extent3D{Width: uint32(width), Height: uint32(height), DepthOrArrayLayers: 1},
		Format:        wgpu.TextureFormatRGBA8Unorm,
		MipLevelCount: 1,
		SampleCount:   1,
	})
	if err != nil {
		return fmt.Errorf("create layer target: %w", err)
	}
	view, err := target.TryCreateView(nil)
	if err != nil {
		target.Destroy()
		target.Release()
		return fmt.Errorf("create layer target view: %w", err)
	}
	texture.targetTexture, texture.targetView, texture.rtt = target, view, true
	return nil
}

func (r *Renderer) rebuildTextGlyphBindGroups() error {
	resources := r.textAtlasResources()
	for key, atlas := range r.textAtlases {
		bindGroup, err := resources.createTextGlyphBindGroup(atlas.view, atlas.sampler, atlas.metricBuffer, r.textGlyphBuffer, r.textLabelBuffer)
		if err != nil {
			return err
		}
		if atlas.glyphBindGroup != nil {
			atlas.glyphBindGroup.Release()
		}
		atlas.glyphBindGroup = bindGroup
		r.textAtlases[key] = atlas
	}
	return nil
}

func (r *Renderer) ensureMSAATarget(width, height int) error {
	if r.msaaSamples <= 1 {
		// No multi-sampling: the pass renders straight to the surface, so
		// free any target a previous configuration allocated.
		releaseTextureView(&r.msaaView)
		releaseTexture(&r.msaaTexture)
		r.msaaWidth, r.msaaHeight = 0, 0
		return nil
	}
	if r.msaaTexture != nil && r.msaaWidth == width && r.msaaHeight == height {
		return nil
	}
	releaseTextureView(&r.msaaView)
	releaseTexture(&r.msaaTexture)
	texture, err := r.device.Device.TryCreateTexture(&wgpu.TextureDescriptor{
		Label:         "Arasy MSAA target",
		Usage:         wgpu.TextureUsageRenderAttachment,
		Dimension:     wgpu.TextureDimension2D,
		Size:          wgpu.Extent3D{Width: uint32(width), Height: uint32(height), DepthOrArrayLayers: 1},
		Format:        r.device.Config.Format,
		MipLevelCount: 1,
		SampleCount:   r.msaaSamples,
	})
	if err != nil {
		return fmt.Errorf("create MSAA target: %w", err)
	}
	view, err := texture.TryCreateView(nil)
	if err != nil {
		texture.Release()
		return fmt.Errorf("create MSAA view: %w", err)
	}
	r.msaaTexture, r.msaaView, r.msaaWidth, r.msaaHeight = texture, view, width, height
	return nil
}

func (r *Renderer) encodeFramePasses(
	runs []tess.StreamRun,
	uniformOffsets []uint32,
	plans []passPlan,
	surfaceView *wgpu.TextureView,
	width, height int,
) error {
	encoder, err := r.device.Device.TryCreateCommandEncoder(nil)
	if err != nil {
		return fmt.Errorf("create render command encoder: %w", err)
	}
	defer encoder.Release()
	sampling := r.timeGPU && r.timing.sampleFrame()
	if cap(r.particleGroupOf) < len(runs) {
		r.particleGroupOf = make([]int, len(runs))
	} else {
		r.particleGroupOf = r.particleGroupOf[:len(runs)]
	}
	groupOf := r.particleGroupOf
	for index := range groupOf {
		groupOf[index] = -1
	}
	offscreenParticles := false
	var timedCompute bool
	if r.particles != nil {
		sims := make([]particleSim, 0)
		for _, run := range runs {
			if run.Kind != tess.DrawRunParticles {
				continue
			}
			plan := plans[run.Pass]
			if sim, ok := r.particles.prepare(run.Particles, tess.CameraForLayer(plan.camera, plan.layerCameras, run.Layer), plan.width, plan.height); ok {
				sims = append(sims, sim)
			}
		}
		var emitWrites, simulateWrites *wgpu.PassTimestampWrites
		if sampling && len(sims) > 0 {
			emitWrites = r.timing.prepareWrites()
			simulateWrites = r.timing.simulateWrites()
			timedCompute = true
		}
		if err := r.particles.encode(encoder, sims, emitWrites, simulateWrites); err != nil {
			return fmt.Errorf("encode particle simulation: %w", err)
		}
		groups := groupParticleRunsForPasses(runs, plans, &groupOf)
		offscreenParticles = r.particleScale > 0 && len(groups) > 0
		if offscreenParticles {
			ow, oh := particleTargetDims(width, height, r.particleScale)
			if err := r.ensureParticleTargets(len(groups), ow, oh); err != nil {
				r.disableParticleOffscreen(err)
				offscreenParticles = false
				for index := range groupOf {
					groupOf[index] = -1
				}
			} else {
				var beginWrites *wgpu.PassTimestampWrites
				if sampling {
					beginWrites = r.timing.renderBeginWrites()
				}
				if err := r.encodeParticleOffscreen(encoder, groups, width, height, ow, oh, beginWrites); err != nil {
					return err
				}
			}
		}
	}
	// An offscreen pass opens the timing interval, so it covers the composites
	// and the gaps between the passes.
	timingOpen := offscreenParticles
	if len(r.meshes.groups) > 0 {
		var beginWrites *wgpu.PassTimestampWrites
		if sampling && !timingOpen {
			beginWrites = r.timing.renderBeginWrites()
		}
		if err := r.encodeMeshes(encoder, beginWrites); err != nil {
			return err
		}
		timingOpen = true
	}
	firstScreen, lastScreen := firstAndLastScreenPass(plans)
	for passIndex, plan := range plans {
		if plan.target != 0 {
			if err := r.encodeTargetPass(encoder, passIndex, plan, runs, uniformOffsets); err != nil {
				return err
			}
			continue
		}
		loadOp := wgpu.LoadOpLoad
		if passIndex == firstScreen {
			loadOp = wgpu.LoadOpClear
		}
		attachment := wgpu.RenderPassColorAttachment{
			View: r.msaaView, ResolveTarget: surfaceView, LoadOp: loadOp,
			StoreOp: wgpu.StoreOpStore, ClearValue: clearColor(r.clear),
		}
		if passIndex == lastScreen {
			attachment.StoreOp = wgpu.StoreOpDiscard
		}
		if r.msaaSamples <= 1 {
			attachment.View, attachment.ResolveTarget = surfaceView, nil
			attachment.StoreOp = wgpu.StoreOpStore
		}
		var writes *wgpu.PassTimestampWrites
		if sampling {
			switch {
			case passIndex == firstScreen && passIndex == lastScreen && !timingOpen:
				writes = r.timing.renderWrites()
			case passIndex == firstScreen && !timingOpen:
				writes = r.timing.renderBeginWrites()
			case passIndex == lastScreen:
				writes = r.timing.renderEndWrites()
			}
		}
		pass, err := encoder.TryBeginRenderPass(&wgpu.RenderPassDescriptor{
			Label: "Arasy camera screen pass", ColorAttachments: []wgpu.RenderPassColorAttachment{attachment}, TimestampWrites: writes,
		})
		if err != nil {
			return fmt.Errorf("begin screen pass: %w", err)
		}
		if err := r.drawScreenPassRuns(pass, passIndex, plan, runs, uniformOffsets, groupOf, offscreenParticles); err != nil {
			pass.Release()
			return err
		}
		if err := pass.TryEnd(); err != nil {
			pass.Release()
			return fmt.Errorf("end screen pass: %w", err)
		}
		pass.Release()
	}
	slot := -1
	if sampling {
		slot = r.timing.encodeResolve(encoder, timedCompute)
	}
	commandBuffer, err := encoder.TryFinish(nil)
	if err != nil {
		return fmt.Errorf("finish render command encoder: %w", err)
	}
	defer commandBuffer.Release()
	r.device.Queue.Submit(commandBuffer)
	if r.timeCPU {
		r.cpuFrame.submittedAt = time.Now()
	}
	if r.timeGPU {
		r.timing.readback(slot)
		r.timing.poll()
		r.timing.drain()
	}
	return nil
}

func firstAndLastScreenPass(plans []passPlan) (int, int) {
	first, last := -1, -1
	for index, plan := range plans {
		if plan.target == 0 {
			if first < 0 {
				first = index
			}
			last = index
		}
	}
	return first, last
}

func (r *Renderer) encodeTargetPass(encoder *wgpu.CommandEncoder, passIndex int, plan passPlan, runs []tess.StreamRun, uniformOffsets []uint32) error {
	target, ok := textureFor(r.textures, plan.target)
	if !ok || target.targetView == nil {
		r.diagnostics.Log(r.log, slog.LevelWarn,
			diagnostic.Key{Code: frameplan.CodeTargetUnavailable, ID: uint64(plan.target)},
			"renderer: pass target has no GPU attachment; pass skipped", "target", plan.target)
		return nil
	}
	pass, err := encoder.TryBeginRenderPass(&wgpu.RenderPassDescriptor{
		Label:            "Arasy render-to-texture pass",
		ColorAttachments: []wgpu.RenderPassColorAttachment{{View: target.targetView, LoadOp: wgpu.LoadOpClear, StoreOp: wgpu.StoreOpStore, ClearValue: wgpu.Color{}}},
	})
	if err != nil {
		return fmt.Errorf("begin render-to-texture pass: %w", err)
	}
	defer pass.Release()
	scissor := scissorState{}
	last := -1
	for index, run := range runs {
		if run.Pass != passIndex {
			continue
		}
		effective := tess.CameraForLayer(plan.camera, plan.layerCameras, run.Layer)
		if err := r.drawRun(pass, run, index, uniformOffsets[index], effective, passViewport(plan.camera, true, plan.width, plan.height), &scissor, plan.width, plan.height, -1, true, false, &last); err != nil {
			return err
		}
	}
	if err := pass.TryEnd(); err != nil {
		return err
	}
	if target.arrayLayer < 0 {
		return nil
	}
	if err := encoder.TryCopyTextureToTexture(
		&wgpu.TexelCopyTextureInfo{Texture: target.targetTexture, Aspect: wgpu.TextureAspectAll},
		&wgpu.TexelCopyTextureInfo{Texture: target.texture, Origin: wgpu.Origin3D{Z: uint32(target.arrayLayer)}, Aspect: wgpu.TextureAspectAll},
		&wgpu.Extent3D{Width: uint32(plan.width), Height: uint32(plan.height), DepthOrArrayLayers: 1},
	); err != nil {
		return fmt.Errorf("copy render target to array layer: %w", err)
	}
	return r.textureResources().encodeMipmaps(encoder, target.texture, target.mipLevels, target.arrayLayer)
}

func (r *Renderer) drawScreenPassRuns(pass *wgpu.RenderPassEncoder, passIndex int, plan passPlan, runs []tess.StreamRun, uniformOffsets []uint32, groupOf []int, offscreenParticles bool) error {
	scissor := scissorState{}
	last := -1
	for index, run := range runs {
		if run.Pass != passIndex {
			continue
		}
		effective := tess.CameraForLayer(plan.camera, plan.layerCameras, run.Layer)
		if err := r.drawRun(pass, run, index, uniformOffsets[index], effective, passViewport(plan.camera, plan.extra, plan.width, plan.height), &scissor, plan.width, plan.height, groupOf[index], false, offscreenParticles, &last); err != nil {
			return err
		}
	}
	return nil
}

func groupParticleRunsForPasses(runs []tess.StreamRun, plans []passPlan, groupOf *[]int) [][]particleRun {
	groups := make([][]particleRun, 0)
	inGroup := false
	basePass := len(plans) - 1
	for index, run := range runs {
		if run.Kind != tess.DrawRunParticles || run.Pass != basePass {
			inGroup = false
			continue
		}
		if !inGroup {
			groups = append(groups, nil)
			inGroup = true
		}
		group := len(groups) - 1
		(*groupOf)[index] = group
		plan := plans[run.Pass]
		groups[group] = append(groups[group], particleRun{
			command: run.Particles,
			camera:  tess.CameraForLayer(plan.camera, plan.layerCameras, run.Layer),
		})
	}
	return groups
}

func passViewport(camera render.Camera, extra bool, width, height int) math2d.Rect {
	if extra {
		return camera.Viewport
	}
	return math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: float64(width), Y: float64(height)})
}

type scissorState struct {
	x, y, width, height uint32
	set                 bool
}

// applyClipScissor sets the scissor for clip and reports if any area remains.
func applyClipScissor(pass *wgpu.RenderPassEncoder, state *scissorState, clip math2d.Rect, camera render.Camera, viewport math2d.Rect, width, height int) bool {
	x, y, sw, sh, visible := particlegpu.ScissorRectWithin(clip, camera, viewport, 1, width, height)
	setScissor(pass, state, uint32(x), uint32(y), uint32(sw), uint32(sh))
	return visible
}

func setScissor(pass *wgpu.RenderPassEncoder, state *scissorState, x, y, width, height uint32) {
	if state.set && state.x == x && state.y == y && state.width == width && state.height == height {
		return
	}
	pass.SetScissorRect(x, y, width, height)
	state.x, state.y, state.width, state.height, state.set = x, y, width, height, true
}

type particleRun struct {
	command render.DrawParticles
	camera  render.Camera
}

// encodeParticleOffscreen records one single-sample render pass per composite
// group, drawing its particle runs into a pooled target cleared to
// transparent black. Painter order inside the group is preserved; ordering
// against the rest of the scene is restored by compositing at the group's
// position in the main pass.
// beginWrites, when non-nil, opens the render timing interval on the first
// offscreen pass so the measurement covers the composites and the gaps between
// passes, not just the main pass.
func (r *Renderer) encodeParticleOffscreen(
	encoder *wgpu.CommandEncoder,
	groups [][]particleRun,
	width, height int,
	ow, oh int,
	beginWrites *wgpu.PassTimestampWrites,
) error {
	for gi, cmds := range groups {
		var writes *wgpu.PassTimestampWrites
		if gi == 0 {
			writes = beginWrites
		}
		pass, err := encoder.TryBeginRenderPass(&wgpu.RenderPassDescriptor{
			Label: "Arasy particle offscreen pass",
			ColorAttachments: []wgpu.RenderPassColorAttachment{{
				View:       r.particleTargets[gi].view,
				LoadOp:     wgpu.LoadOpClear,
				StoreOp:    wgpu.StoreOpStore,
				ClearValue: wgpu.Color{},
			}},
			TimestampWrites: writes,
		})
		if err != nil {
			return fmt.Errorf("begin particle offscreen pass: %w", err)
		}
		scissor := scissorState{}
		for _, run := range cmds {
			r.particles.drawTo(pass, run.command, run.camera, passViewport(render.Camera{}, false, width, height), &scissor, width, height, r.particleScale, ow, oh, true, false)
		}
		if err := pass.TryEnd(); err != nil {
			pass.Release()
			return fmt.Errorf("end particle offscreen pass: %w", err)
		}
		pass.Release()
	}
	return nil
}

func (r *Renderer) drawRun(
	pass *wgpu.RenderPassEncoder,
	run tess.StreamRun,
	runIndex int,
	uniformOffset uint32,
	camera render.Camera,
	viewport math2d.Rect,
	scissor *scissorState,
	width, height int,
	group int,
	renderTarget bool,
	offscreenParticles bool,
	lastComposited *int,
) error {
	if !applyClipScissor(pass, scissor, math2d.Rect{}, camera, viewport, width, height) {
		return nil
	}
	additive := run.Blend == render.BlendAdditive
	switch run.Kind {
	case tess.DrawRunSolid:
		if renderTarget {
			pass.SetPipeline(pick(additive, r.targetSolidAddPipeline, r.targetSolidPipeline))
		} else {
			pass.SetPipeline(pick(additive, r.solidAddPipeline, r.solidPipeline))
		}
		pass.SetVertexBuffer(0, r.solidBuffer, 0, uint64(r.solidCap))
		pass.Draw(uint32(run.VertexCount), 1, uint32(run.ByteOffset/tess.SolidVertexStride), 0)
	case tess.DrawRunTextured:
		texture, ok := textureFor(r.textures, run.Texture)
		if !ok {
			return nil
		}
		if renderTarget {
			pass.SetPipeline(pick(additive, r.targetTexturedAddPipeline, r.targetTexturedPipeline))
			pass.SetBindGroup(0, texture.targetBindGroup, nil)
		} else {
			pass.SetPipeline(pick(additive, r.texturedAddPipeline, r.texturedPipeline))
			pass.SetBindGroup(0, texture.bindGroup, nil)
		}
		pass.SetVertexBuffer(0, r.texBuffer, 0, uint64(r.texCap))
		pass.Draw(uint32(run.VertexCount), 1, uint32(run.ByteOffset/tess.TexVertexStride), 0)
	case tess.DrawRunSprites:
		bindGroup := r.spriteArrayBindGroup
		if !r.spriteArrayEnabled {
			texture, ok := textureFor(r.textures, run.Texture)
			if !ok || texture.spriteBindGroup == nil {
				return nil
			}
			bindGroup = texture.spriteBindGroup
		}
		pass.SetPipeline(r.spritePipelineFor(r.spriteArrayEnabled, additive, renderTarget))
		pass.SetBindGroup(0, bindGroup, []uint32{uniformOffset})
		pass.Draw(uint32(run.VertexCount*6), 1, uint32(run.ByteOffset/tess.SpriteStride*6), 0)
	case tess.DrawRunText:
		atlas, ok, err := r.textAtlasResources().textAtlasFor(r.textAtlases, r.fontProvider, run.AtlasKey)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		if renderTarget {
			pass.SetPipeline(pick(additive, r.targetTextGlyphAddPipeline, r.targetTextGlyphPipeline))
		} else {
			pass.SetPipeline(pick(additive, r.textGlyphAddPipeline, r.textGlyphPipeline))
		}
		pass.SetBindGroup(0, atlas.glyphBindGroup, []uint32{uniformOffset})
		pass.Draw(uint32(run.VertexCount*6), 1, uint32(run.ByteOffset/tess.TextGlyphStride*6), 0)
	case tess.DrawRunSlugText:
		if r.slug.bindGroup == nil {
			return nil
		}
		if renderTarget {
			pass.SetPipeline(pick(additive, r.slug.targetAdd, r.slug.target))
		} else {
			pass.SetPipeline(pick(additive, r.slug.mainAdd, r.slug.main))
		}
		pass.SetBindGroup(0, r.slug.bindGroup, []uint32{uniformOffset})
		pass.Draw(uint32(run.VertexCount*6), 1, uint32(run.ByteOffset/tess.SlugInstanceStride*6), 0)
	case tess.DrawRunParticles:
		if r.particles == nil {
			return nil
		}
		if renderTarget {
			r.particles.drawTarget(pass, run.Particles, camera, viewport, scissor, width, height)
			return nil
		}
		if !offscreenParticles || group < 0 {
			r.particles.draw(pass, run.Particles, camera, viewport, scissor, width, height)
			return nil
		}
		if group == *lastComposited {
			return nil
		}
		*lastComposited = group
		pass.SetPipeline(r.compositePipeline)
		pass.SetBindGroup(0, r.particleTargets[group].bindGroup, nil)
		pass.Draw(3, 1, 0, 0)
	case tess.DrawRunSpriteBatch:
		batch := r.spriteBatchRuns[runIndex]
		if batch == nil {
			return nil
		}
		if applyClipScissor(pass, scissor, run.SpriteBatch.Clip, camera, viewport, width, height) {
			for i, rg := range batch.ranges {
				if batch.bindGroups[i] == nil || rg.Count == 0 {
					continue
				}
				array := r.spriteArrayEnabled && !rg.Missing
				if batch.animated {
					// The animated pipeline has no additive variant.
					pass.SetPipeline(r.spriteBatchAnimPipelineFor(array, renderTarget))
					pass.SetBindGroup(0, batch.bindGroups[i], []uint32{r.batchAnimOffsets[runIndex]})
				} else {
					pass.SetPipeline(r.spritePipelineFor(array, additive, renderTarget))
					pass.SetBindGroup(0, batch.bindGroups[i], []uint32{uniformOffset})
				}
				pass.Draw(uint32(rg.Count*6), 1, uint32(rg.Start*6), 0)
			}
		}
		if run.SpriteBatch.Clip.Width() > 0 && run.SpriteBatch.Clip.Height() > 0 {
			applyClipScissor(pass, scissor, math2d.Rect{}, camera, viewport, width, height)
		}
	case tess.DrawRunTextBatch:
		batch := r.textBatchRuns[runIndex]
		if batch == nil {
			return nil
		}
		if applyClipScissor(pass, scissor, run.TextBatch.Clip, camera, viewport, width, height) {
			glyphPipeline := pick(additive, r.textGlyphAddPipeline, r.textGlyphPipeline)
			slugPipeline := pick(additive, r.slug.mainAdd, r.slug.main)
			if renderTarget {
				glyphPipeline = pick(additive, r.targetTextGlyphAddPipeline, r.targetTextGlyphPipeline)
				slugPipeline = pick(additive, r.slug.targetAdd, r.slug.target)
			}
			for _, rg := range batch.ranges {
				bindGroup, pipeline := rg.bindGroup, glyphPipeline
				if rg.slug {
					bindGroup, pipeline = batch.slugBindGroup, slugPipeline
				}
				if bindGroup == nil {
					continue
				}
				pass.SetPipeline(pipeline)
				pass.SetBindGroup(0, bindGroup, []uint32{uniformOffset})
				pass.Draw(uint32(rg.count*6), 1, uint32(rg.start*6), 0)
			}
		}
		if run.TextBatch.Clip.Width() > 0 && run.TextBatch.Clip.Height() > 0 {
			applyClipScissor(pass, scissor, math2d.Rect{}, camera, viewport, width, height)
		}
	case tess.DrawRunMesh:
		if !renderTarget {
			r.drawMeshGroup(pass, runIndex)
		}
	}
	return nil
}

func (r *Renderer) textureResources() textureResources {
	return textureResources{
		device:                 r.device.Device,
		queue:                  r.device.Queue,
		texturedPipeline:       r.texturedPipeline,
		targetTexturedPipeline: r.targetTexturedPipeline,
		mipPipeline:            r.mipPipeline,
		textureSampler:         r.textureSampler,
		mipSampler:             r.mipSampler,
	}
}

func (r *Renderer) textAtlasResources() textAtlasResources {
	return textAtlasResources{
		device:            r.device.Device,
		queue:             r.device.Queue,
		textGlyphPipeline: r.textGlyphPipeline,
		glyphBuffer:       r.textGlyphBuffer,
		labelBuffer:       r.textLabelBuffer,
		uniformBuffer:     r.spriteUniform,
	}
}

func (r *Renderer) recordErr(err error) {
	if r.err == nil {
		r.err = err
	}
}

func textureFor(textures []gpuTexture, id render.TextureID) (gpuTexture, bool) {
	if id == 0 || int(id) >= len(textures) || textures[id].bindGroup == nil {
		return gpuTexture{}, false
	}
	return textures[id], true
}
func clearColor(color render.Color) wgpu.Color {
	return wgpu.Color{R: color.R * color.A, G: color.G * color.A, B: color.B * color.A, A: 1}
}
func alphaBlend() *wgpu.BlendState {
	return &wgpu.BlendState{
		Color: wgpu.BlendComponent{
			Operation: wgpu.BlendOperationAdd,
			SrcFactor: wgpu.BlendFactorSrcAlpha,
			DstFactor: wgpu.BlendFactorOneMinusSrcAlpha,
		},
		Alpha: wgpu.BlendComponent{
			Operation: wgpu.BlendOperationAdd,
			SrcFactor: wgpu.BlendFactorOne,
			DstFactor: wgpu.BlendFactorOneMinusSrcAlpha,
		},
	}
}
func premultipliedBlend() *wgpu.BlendState {
	return &wgpu.BlendState{Color: wgpu.BlendComponent{
		Operation: wgpu.BlendOperationAdd,
		SrcFactor: wgpu.BlendFactorOne,
		DstFactor: wgpu.BlendFactorOneMinusSrcAlpha},
		Alpha: wgpu.BlendComponent{
			Operation: wgpu.BlendOperationAdd,
			SrcFactor: wgpu.BlendFactorOne,
			DstFactor: wgpu.BlendFactorOneMinusSrcAlpha,
		},
	}
}

// pick selects the additive variant of a pipeline when the run asks for it.
func pick(additive bool, add, alpha *wgpu.RenderPipeline) *wgpu.RenderPipeline {
	if additive {
		return add
	}
	return alpha
}

// additiveStraightBlend is the additive operator for pipelines whose shaders
// output straight (non-premultiplied) alpha: the source color is scaled by
// its own alpha before being summed, so a faint glow adds faintly.
func additiveStraightBlend() *wgpu.BlendState {
	return &wgpu.BlendState{
		Color: wgpu.BlendComponent{
			Operation: wgpu.BlendOperationAdd,
			SrcFactor: wgpu.BlendFactorSrcAlpha,
			DstFactor: wgpu.BlendFactorOne},
		Alpha: wgpu.BlendComponent{
			Operation: wgpu.BlendOperationAdd,
			SrcFactor: wgpu.BlendFactorOne,
			DstFactor: wgpu.BlendFactorOne},
	}
}

func additiveBlend() *wgpu.BlendState {
	return &wgpu.BlendState{
		Color: wgpu.BlendComponent{
			Operation: wgpu.BlendOperationAdd,
			SrcFactor: wgpu.BlendFactorOne,
			DstFactor: wgpu.BlendFactorOne},
		Alpha: wgpu.BlendComponent{
			Operation: wgpu.BlendOperationAdd,
			SrcFactor: wgpu.BlendFactorOne,
			DstFactor: wgpu.BlendFactorOne},
	}
}

func solidVertexLayout() []wgpu.VertexBufferLayout {
	return []wgpu.VertexBufferLayout{
		{
			ArrayStride: tess.SolidVertexStride,
			StepMode:    wgpu.VertexStepModeVertex,
			Attributes: []wgpu.VertexAttribute{
				{ShaderLocation: 0, Offset: 0, Format: wgpu.VertexFormatFloat32x2},
				{ShaderLocation: 1, Offset: 8, Format: wgpu.VertexFormatFloat32x4},
			},
		},
	}
}

func texturedVertexLayout() []wgpu.VertexBufferLayout {
	return []wgpu.VertexBufferLayout{
		{
			ArrayStride: tess.TexVertexStride,
			StepMode:    wgpu.VertexStepModeVertex,
			Attributes: []wgpu.VertexAttribute{
				{ShaderLocation: 0, Offset: 0, Format: wgpu.VertexFormatFloat32x4},
				{ShaderLocation: 1, Offset: 16, Format: wgpu.VertexFormatFloat32x4},
				{ShaderLocation: 2, Offset: 32, Format: wgpu.VertexFormatFloat32x2},
			},
		},
	}
}

func releaseBuffer(buffer **wgpu.Buffer) {
	if *buffer != nil {
		// Release is a no-op on js, so only Destroy frees the GPU memory there.
		(*buffer).Destroy()
		(*buffer).Release()
		*buffer = nil
	}
}

func releasePipeline(pipeline **wgpu.RenderPipeline) {
	if *pipeline != nil {
		(*pipeline).Release()
		*pipeline = nil
	}
}

func releaseSampler(sampler **wgpu.Sampler) {
	if *sampler != nil {
		(*sampler).Release()
		*sampler = nil
	}
}

func releaseTextureView(view **wgpu.TextureView) {
	if *view != nil {
		(*view).Release()
		*view = nil
	}
}

func releasePipelineLayout(layout **wgpu.PipelineLayout) {
	if *layout != nil {
		(*layout).Release()
		*layout = nil
	}
}

func releaseTexture(texture **wgpu.Texture) {
	if *texture != nil {
		(*texture).Destroy()
		(*texture).Release()
		*texture = nil
	}
}
