// Damage numbers plugin (gotmod-dmg.dll): shows the damage each hit deals
// as a number rising above the character that took it.
//
// The game's hit function, exe+694440(entity, hit info) in
// 1053.8.1212.1408, applies a hit to a character; its health is the float
// at entity+0x1974 (max at +0x1970). The detour compares the health before
// and after. The numbers are drawn in gm_present with D3D12 on the game's
// back buffer.
#define COBJMACROS
#define WIDL_C_INLINE_WRAPPERS
#include <initguid.h>
#include <windows.h>
#include <d3d12.h>
#include <d3dcompiler.h>
#include <dxgi1_4.h>
#include <math.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "font.h"
#include "plugin.h"

// Only the plugin API is exported (initguid.h would export every GUID).
#define EXPORT __declspec(dllexport)
EXPORT const int gm_api = GM_API;

// Game offsets.
#define HP_OFF 0x1974
#define HP_MAX_OFF 0x1970
#define POS_OFF 0x120     // character position (feet), cm
#define CAM_MATRIX 0x100  // camera world matrix: rows forward, left, up, position
#define CAM_VFOV 0x670    // vertical FOV, radians
#define CAM_ASPECT 0x67c
#define CAM_TARGET 0x820  // the character the camera follows
#define CAM_TARGET2 0x808 // ... when the first is not set

// plog appends a line to gotmod-hook.log next to the game exe.
static void plog(const char *format, ...) {
	char path[MAX_PATH], line[1024];
	DWORD n = GetModuleFileNameA(NULL, path, MAX_PATH);
	while (n > 0 && path[n - 1] != '\\')
		n--;
	if (n == 0 || n + 16 > MAX_PATH)
		return;
	strcpy(path + n, "gotmod-hook.log");
	SYSTEMTIME t;
	GetLocalTime(&t);
	int k = snprintf(line, sizeof line, "%02d:%02d:%02d.%03d   dmg.dll: ", t.wHour, t.wMinute, t.wSecond, t.wMilliseconds);
	va_list ap;
	va_start(ap, format);
	k += vsnprintf(line + k, sizeof line - k - 2, format, ap);
	va_end(ap);
	if (k > (int)sizeof line - 2)
		k = sizeof line - 2;
	line[k++] = '\n';
	HANDLE f = CreateFileA(path, FILE_APPEND_DATA, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_ALWAYS, 0, NULL);
	if (f == INVALID_HANDLE_VALUE)
		return;
	DWORD w;
	WriteFile(f, line, k, &w, NULL);
	CloseHandle(f);
}

static int safe_read(DWORD64 addr, void *out, SIZE_T n) {
	SIZE_T got;
	return addr && ReadProcessMemory(GetCurrentProcess(), (void *)addr, out, n, &got) && got == n;
}

static double now_s(void) {
	static LARGE_INTEGER freq;
	LARGE_INTEGER t;
	if (!freq.QuadPart)
		QueryPerformanceFrequency(&freq);
	QueryPerformanceCounter(&t);
	return (double)t.QuadPart / (double)freq.QuadPart;
}

// Settings (gotmod-dmg.ini, re-read when it changes).
static struct {
	int enabled;
	float size;     // text height in pixels at 1080p
	float duration; // seconds
	float merge;    // seconds: hits on one character closer than this add up
	float rise;     // pixels at 1080p over the duration
	float height;   // cm above the character's feet
	int show_taken; // also show damage the player takes
	float max_dist; // m from the player, 0 = any
} cfg = {1, 34, 1.2f, 0.4f, 60, 190, 0, 25};

static void load_ini(void) {
	static DWORD last_check;
	static FILETIME stamp;
	DWORD now = GetTickCount();
	if (last_check && now - last_check < 1000)
		return;
	last_check = now;
	char path[MAX_PATH];
	DWORD n = GetModuleFileNameA(NULL, path, MAX_PATH);
	while (n > 0 && path[n - 1] != '\\')
		n--;
	if (n == 0 || n + 16 > MAX_PATH)
		return;
	strcpy(path + n, "gotmod-dmg.ini");
	WIN32_FILE_ATTRIBUTE_DATA fa;
	if (!GetFileAttributesExA(path, GetFileExInfoStandard, &fa) || !CompareFileTime(&fa.ftLastWriteTime, &stamp))
		return;
	stamp = fa.ftLastWriteTime;
	FILE *f = fopen(path, "r");
	if (!f)
		return;
	char line[512];
	while (fgets(line, sizeof line, f)) {
		char *c = strchr(line, '#');
		if (c)
			*c = 0;
		char key[64], val[256];
		if (sscanf(line, " %63[a-z_0-9] = %255[^\n]", key, val) != 2)
			continue;
		float v = (float)atof(val);
		if (!strcmp(key, "enabled"))
			cfg.enabled = v != 0;
		else if (!strcmp(key, "size"))
			cfg.size = v;
		else if (!strcmp(key, "duration"))
			cfg.duration = v > 0.1f ? v : 0.1f;
		else if (!strcmp(key, "merge"))
			cfg.merge = v;
		else if (!strcmp(key, "rise"))
			cfg.rise = v;
		else if (!strcmp(key, "height"))
			cfg.height = v;
		else if (!strcmp(key, "show_taken"))
			cfg.show_taken = v != 0;
		else if (!strcmp(key, "max_distance"))
			cfg.max_dist = v;
	}
	fclose(f);
	plog("settings: enabled %d size %.0f duration %.1f merge %.2f rise %.0f height %.0f show_taken %d max_distance %.0f",
	     cfg.enabled, cfg.size, cfg.duration, cfg.merge, cfg.rise, cfg.height, cfg.show_taken, cfg.max_dist);
}

// Game addresses, filled in by the host (see hooks).
static unsigned long long cam_global; // pointer to the camera entity

EXPORT void gm_init(int ok) {
	if (!ok)
		plog("game code not found: no damage numbers");
	load_ini();
}

static DWORD64 player(void) {
	DWORD64 cam = 0, p = 0;
	if (!safe_read(cam_global, &cam, 8) || !cam)
		return 0;
	if (!safe_read(cam + CAM_TARGET, &p, 8) || !p)
		safe_read(cam + CAM_TARGET2, &p, 8);
	return p;
}

// Numbers on screen. Hits arrive on game threads, drawing happens on the
// render thread.
#define NNUM 64
struct num {
	DWORD64 ent;
	float pos[3]; // world, cm
	float amount;
	double start, last; // first and latest hit
	int kill, taken;
};
static struct num nums[NNUM];
static SRWLOCK nums_lock = SRWLOCK_INIT;

static void add_hit(DWORD64 ent, float amount, int kill, int taken) {
	float p[3], me[3];
	if (!safe_read(ent + POS_OFF, p, sizeof p))
		return;
	if (cfg.max_dist > 0 && !taken) {
		if (!safe_read(player() + POS_OFF, me, sizeof me))
			return;
		float dx = p[0] - me[0], dy = p[1] - me[1], dz = p[2] - me[2], r = cfg.max_dist * 100;
		if (dx * dx + dy * dy + dz * dz > r * r)
			return;
	}
	double t = now_s();
	AcquireSRWLockExclusive(&nums_lock);
	struct num *n = NULL, *oldest = &nums[0];
	for (int i = 0; i < NNUM; i++) {
		struct num *m = &nums[i];
		if (m->ent == ent && !m->kill && t - m->last < cfg.merge) {
			n = m;
			break;
		}
		if (m->start < oldest->start)
			oldest = m;
	}
	if (n) {
		n->amount += amount;
		n->kill = kill;
		n->start = n->last = t;
		memcpy(n->pos, p, sizeof p);
	} else {
		*oldest = (struct num){ent, {p[0], p[1], p[2]}, amount, t, t, kill, taken};
	}
	ReleaseSRWLockExclusive(&nums_lock);
}

typedef unsigned long long (*fn4)(unsigned long long, unsigned long long, unsigned long long, unsigned long long);
static fn4 hit_orig;

// hit is the game's hit function, hit(entity, hit info).
static unsigned long long hit(unsigned long long a, unsigned long long b, unsigned long long c, unsigned long long d) {
	float before = 0, after = 0;
	int have = safe_read(a + HP_OFF, &before, 4);
	unsigned long long r = hit_orig(a, b, c, d);
	if (have && safe_read(a + HP_OFF, &after, 4) && after < before && cfg.enabled) {
		int taken = a == player();
		if (!taken || cfg.show_taken)
			add_hit(a, before - after, after <= 0, taken);
	}
	return r;
}

// Hooks and addresses for the host (plugin.h); RVAs in 1053.8.1212.1408.
static const struct gm_hook hooks[] = {
    // a character takes a hit: (entity, hit info), exe+694440
    {"hit", "40 55 53 56 57 41 55 41 56 48 8d 6c 24 a8 48 81 ec 58 01 00 00", GM_HOOK_DETOUR, 5, 0, 0, GM_REQUIRED, hit,
     (void **)&hit_orig, NULL},
    // pointer to the camera entity, exe+1edbe48
    {"camGlobal", "48 8b 1d ?? ?? ?? ?? 88 15 ?? ?? ?? ?? 48 85 db", GM_ADDR, 0, 3, 7, GM_REQUIRED, NULL, NULL, &cam_global},
};

EXPORT int gm_hooks(const struct gm_hook **out) {
	*out = hooks;
	return sizeof hooks / sizeof hooks[0];
}

// Drawing.

struct vert {
	float x, y, u, v;
	float fill[4], edge[4];
};
#define MAXV (NNUM * 8 * 6)
#define NFRAMES 8

static const char shader_src[] =
    "cbuffer c : register(b0) { float2 inv_size; };\n"
    "struct V { float2 pos : POSITION; float2 uv : TEXCOORD; float4 fill : COLOR0; float4 edge : COLOR1; };\n"
    "struct P { float4 pos : SV_Position; float2 uv : TEXCOORD; float4 fill : COLOR0; float4 edge : COLOR1; };\n"
    "P vs(V v) {\n"
    "	P p;\n"
    "	p.pos = float4(v.pos.x * inv_size.x * 2 - 1, 1 - v.pos.y * inv_size.y * 2, 0, 1);\n"
    "	p.uv = v.uv; p.fill = v.fill; p.edge = v.edge;\n"
    "	return p;\n"
    "}\n"
    "Texture2D tex : register(t0);\n"
    "SamplerState smp : register(s0);\n"
    "float4 ps(P p) : SV_Target {\n"
    "	float2 a = tex.Sample(smp, p.uv).rg;\n"
    "	float fa = a.r * p.fill.a, ea = (1 - a.r) * a.g * p.edge.a;\n"
    "	return float4(p.fill.rgb * fa + p.edge.rgb * ea, fa + ea);\n" // premultiplied
    "}\n";

static struct {
	int failed; // set once: drawing stays off
	ID3D12Device *dev;
	ID3D12CommandQueue *queue;
	ID3D12RootSignature *rs;
	ID3DBlob *vs, *ps;
	ID3D12PipelineState *pso;
	DXGI_FORMAT pso_fmt;
	ID3D12DescriptorHeap *rtv, *srv;
	UINT rtv_step;
	ID3D12Resource *font, *font_upload, *vb;
	struct vert *vb_map;
	int font_ready;
	ID3D12CommandAllocator *alloc[NFRAMES];
	UINT64 alloc_fence[NFRAMES];
	ID3D12GraphicsCommandList *list;
	ID3D12Fence *fence;
	UINT64 fence_n;
	HANDLE event;
	IDXGISwapChain *sc;
	IDXGISwapChain3 *sc3;
} g;

static void fail(const char *what, HRESULT hr) {
	plog("drawing off: %s failed (%08lx)", what, (unsigned long)hr);
	g.failed = 1;
}

static void wait_idle(void) {
	if (g.fence && g.queue && g.fence_n && ID3D12Fence_GetCompletedValue(g.fence) < g.fence_n) {
		ID3D12Fence_SetEventOnCompletion(g.fence, g.fence_n, g.event);
		WaitForSingleObject(g.event, 2000);
	}
}

#define RELEASE(p)                                                    \
	do {                                                          \
		if (p) {                                              \
			IUnknown_Release((IUnknown *)(p));            \
			(p) = NULL;                                   \
		}                                                     \
	} while (0)

static void release_all(void) {
	wait_idle();
	RELEASE(g.sc3);
	g.sc = NULL;
	RELEASE(g.list);
	for (int i = 0; i < NFRAMES; i++)
		RELEASE(g.alloc[i]);
	RELEASE(g.vb);
	RELEASE(g.font_upload);
	RELEASE(g.font);
	RELEASE(g.srv);
	RELEASE(g.rtv);
	RELEASE(g.pso);
	RELEASE(g.vs);
	RELEASE(g.ps);
	RELEASE(g.rs);
	RELEASE(g.fence);
	RELEASE(g.queue);
	RELEASE(g.dev);
	if (g.event)
		CloseHandle(g.event);
	memset(&g, 0, sizeof g);
}

static int compile(pD3DCompile comp, const char *entry, const char *target, ID3DBlob **out) {
	ID3DBlob *errs = NULL;
	HRESULT hr = comp(shader_src, sizeof shader_src - 1, "dmg", NULL, NULL, entry, target, 0, 0, out, &errs);
	if (FAILED(hr)) {
		plog("shader %s: %s", entry, errs ? (const char *)ID3D10Blob_GetBufferPointer(errs) : "?");
		RELEASE(errs);
		return 0;
	}
	RELEASE(errs);
	return 1;
}

static D3D12_HEAP_PROPERTIES heap(D3D12_HEAP_TYPE t) {
	D3D12_HEAP_PROPERTIES h = {t};
	return h;
}

static D3D12_RESOURCE_DESC buffer_desc(UINT64 size) {
	D3D12_RESOURCE_DESC d = {D3D12_RESOURCE_DIMENSION_BUFFER};
	d.Width = size;
	d.Height = 1;
	d.DepthOrArraySize = 1;
	d.MipLevels = 1;
	d.SampleDesc.Count = 1;
	d.Layout = D3D12_TEXTURE_LAYOUT_ROW_MAJOR;
	return d;
}

// init creates everything that does not depend on the swap chain.
static int init(ID3D12CommandQueue *queue) {
	HRESULT hr;
	g.queue = queue;
	ID3D12CommandQueue_AddRef(queue);
	if (FAILED(hr = ID3D12CommandQueue_GetDevice(queue, &IID_ID3D12Device, (void **)&g.dev)))
		return fail("GetDevice", hr), 0;

	HMODULE d3d12 = GetModuleHandleA("d3d12.dll"), dc = LoadLibraryA("d3dcompiler_47.dll");
	PFN_D3D12_SERIALIZE_ROOT_SIGNATURE serialize =
	    d3d12 ? (PFN_D3D12_SERIALIZE_ROOT_SIGNATURE)(void *)GetProcAddress(d3d12, "D3D12SerializeRootSignature") : NULL;
	pD3DCompile comp = dc ? (pD3DCompile)(void *)GetProcAddress(dc, "D3DCompile") : NULL;
	if (!serialize || !comp)
		return fail("loading D3D12SerializeRootSignature / D3DCompile", 0), 0;
	if (!compile(comp, "vs", "vs_5_0", &g.vs) || !compile(comp, "ps", "ps_5_0", &g.ps))
		return fail("shader compile", 0), 0;

	D3D12_DESCRIPTOR_RANGE range = {D3D12_DESCRIPTOR_RANGE_TYPE_SRV, 1, 0, 0, 0};
	D3D12_ROOT_PARAMETER params[2] = {0};
	params[0].ParameterType = D3D12_ROOT_PARAMETER_TYPE_32BIT_CONSTANTS;
	params[0].Constants.Num32BitValues = 2;
	params[0].ShaderVisibility = D3D12_SHADER_VISIBILITY_VERTEX;
	params[1].ParameterType = D3D12_ROOT_PARAMETER_TYPE_DESCRIPTOR_TABLE;
	params[1].DescriptorTable.NumDescriptorRanges = 1;
	params[1].DescriptorTable.pDescriptorRanges = &range;
	params[1].ShaderVisibility = D3D12_SHADER_VISIBILITY_PIXEL;
	D3D12_STATIC_SAMPLER_DESC smp = {0};
	smp.Filter = D3D12_FILTER_MIN_MAG_MIP_LINEAR;
	smp.AddressU = smp.AddressV = smp.AddressW = D3D12_TEXTURE_ADDRESS_MODE_CLAMP;
	smp.MaxLOD = D3D12_FLOAT32_MAX;
	smp.ShaderVisibility = D3D12_SHADER_VISIBILITY_PIXEL;
	D3D12_ROOT_SIGNATURE_DESC rsd = {2, params, 1, &smp, D3D12_ROOT_SIGNATURE_FLAG_ALLOW_INPUT_ASSEMBLER_INPUT_LAYOUT};
	ID3DBlob *blob = NULL, *errs = NULL;
	if (FAILED(hr = serialize(&rsd, D3D_ROOT_SIGNATURE_VERSION_1, &blob, &errs))) {
		RELEASE(errs);
		return fail("D3D12SerializeRootSignature", hr), 0;
	}
	hr = ID3D12Device_CreateRootSignature(g.dev, 0, ID3D10Blob_GetBufferPointer(blob), ID3D10Blob_GetBufferSize(blob),
					      &IID_ID3D12RootSignature, (void **)&g.rs);
	RELEASE(blob);
	if (FAILED(hr))
		return fail("CreateRootSignature", hr), 0;

	D3D12_DESCRIPTOR_HEAP_DESC hd = {D3D12_DESCRIPTOR_HEAP_TYPE_RTV, NFRAMES};
	if (FAILED(hr = ID3D12Device_CreateDescriptorHeap(g.dev, &hd, &IID_ID3D12DescriptorHeap, (void **)&g.rtv)))
		return fail("RTV heap", hr), 0;
	g.rtv_step = ID3D12Device_GetDescriptorHandleIncrementSize(g.dev, D3D12_DESCRIPTOR_HEAP_TYPE_RTV);
	D3D12_DESCRIPTOR_HEAP_DESC sd = {D3D12_DESCRIPTOR_HEAP_TYPE_CBV_SRV_UAV, 1, D3D12_DESCRIPTOR_HEAP_FLAG_SHADER_VISIBLE};
	if (FAILED(hr = ID3D12Device_CreateDescriptorHeap(g.dev, &sd, &IID_ID3D12DescriptorHeap, (void **)&g.srv)))
		return fail("SRV heap", hr), 0;

	// font texture and its upload buffer (copied on the first frame)
	D3D12_RESOURCE_DESC td = {D3D12_RESOURCE_DIMENSION_TEXTURE2D};
	td.Width = FONT_W;
	td.Height = FONT_H;
	td.DepthOrArraySize = 1;
	td.MipLevels = 1;
	td.Format = DXGI_FORMAT_R8G8_UNORM;
	td.SampleDesc.Count = 1;
	D3D12_HEAP_PROPERTIES hdef = heap(D3D12_HEAP_TYPE_DEFAULT), hup = heap(D3D12_HEAP_TYPE_UPLOAD);
	if (FAILED(hr = ID3D12Device_CreateCommittedResource(g.dev, &hdef, D3D12_HEAP_FLAG_NONE, &td,
							     D3D12_RESOURCE_STATE_COPY_DEST, NULL, &IID_ID3D12Resource,
							     (void **)&g.font)))
		return fail("font texture", hr), 0;
	D3D12_RESOURCE_DESC ud = buffer_desc(sizeof font_atlas);
	if (FAILED(hr = ID3D12Device_CreateCommittedResource(g.dev, &hup, D3D12_HEAP_FLAG_NONE, &ud,
							     D3D12_RESOURCE_STATE_GENERIC_READ, NULL, &IID_ID3D12Resource,
							     (void **)&g.font_upload)))
		return fail("font upload", hr), 0;
	void *p;
	if (FAILED(hr = ID3D12Resource_Map(g.font_upload, 0, NULL, &p)))
		return fail("font map", hr), 0;
	memcpy(p, font_atlas, sizeof font_atlas);
	ID3D12Resource_Unmap(g.font_upload, 0, NULL);
	D3D12_SHADER_RESOURCE_VIEW_DESC srvd = {DXGI_FORMAT_R8G8_UNORM, D3D12_SRV_DIMENSION_TEXTURE2D,
						D3D12_DEFAULT_SHADER_4_COMPONENT_MAPPING};
	srvd.Texture2D.MipLevels = 1;
	ID3D12Device_CreateShaderResourceView(g.dev, g.font, &srvd,
					      ID3D12DescriptorHeap_GetCPUDescriptorHandleForHeapStart(g.srv));

	D3D12_RESOURCE_DESC vd = buffer_desc(sizeof(struct vert) * MAXV * NFRAMES);
	if (FAILED(hr = ID3D12Device_CreateCommittedResource(g.dev, &hup, D3D12_HEAP_FLAG_NONE, &vd,
							     D3D12_RESOURCE_STATE_GENERIC_READ, NULL, &IID_ID3D12Resource,
							     (void **)&g.vb)))
		return fail("vertex buffer", hr), 0;
	if (FAILED(hr = ID3D12Resource_Map(g.vb, 0, NULL, (void **)&g.vb_map)))
		return fail("vertex map", hr), 0;

	for (int i = 0; i < NFRAMES; i++)
		if (FAILED(hr = ID3D12Device_CreateCommandAllocator(g.dev, D3D12_COMMAND_LIST_TYPE_DIRECT,
								    &IID_ID3D12CommandAllocator, (void **)&g.alloc[i])))
			return fail("CreateCommandAllocator", hr), 0;
	if (FAILED(hr = ID3D12Device_CreateCommandList(g.dev, 0, D3D12_COMMAND_LIST_TYPE_DIRECT, g.alloc[0], NULL,
						       &IID_ID3D12GraphicsCommandList, (void **)&g.list)))
		return fail("CreateCommandList", hr), 0;
	ID3D12GraphicsCommandList_Close(g.list);
	if (FAILED(hr = ID3D12Device_CreateFence(g.dev, 0, D3D12_FENCE_FLAG_NONE, &IID_ID3D12Fence, (void **)&g.fence)))
		return fail("CreateFence", hr), 0;
	g.event = CreateEventA(NULL, FALSE, FALSE, NULL);
	plog("drawing ready");
	return 1;
}

static int make_pso(DXGI_FORMAT fmt) {
	if (g.pso && g.pso_fmt == fmt)
		return 1;
	wait_idle();
	RELEASE(g.pso);
	D3D12_INPUT_ELEMENT_DESC il[] = {
	    {"POSITION", 0, DXGI_FORMAT_R32G32_FLOAT, 0, 0, D3D12_INPUT_CLASSIFICATION_PER_VERTEX_DATA, 0},
	    {"TEXCOORD", 0, DXGI_FORMAT_R32G32_FLOAT, 0, 8, D3D12_INPUT_CLASSIFICATION_PER_VERTEX_DATA, 0},
	    {"COLOR", 0, DXGI_FORMAT_R32G32B32A32_FLOAT, 0, 16, D3D12_INPUT_CLASSIFICATION_PER_VERTEX_DATA, 0},
	    {"COLOR", 1, DXGI_FORMAT_R32G32B32A32_FLOAT, 0, 32, D3D12_INPUT_CLASSIFICATION_PER_VERTEX_DATA, 0},
	};
	D3D12_GRAPHICS_PIPELINE_STATE_DESC d = {0};
	d.pRootSignature = g.rs;
	d.VS.pShaderBytecode = ID3D10Blob_GetBufferPointer(g.vs);
	d.VS.BytecodeLength = ID3D10Blob_GetBufferSize(g.vs);
	d.PS.pShaderBytecode = ID3D10Blob_GetBufferPointer(g.ps);
	d.PS.BytecodeLength = ID3D10Blob_GetBufferSize(g.ps);
	D3D12_RENDER_TARGET_BLEND_DESC *b = &d.BlendState.RenderTarget[0];
	b->BlendEnable = TRUE;
	b->SrcBlend = D3D12_BLEND_ONE;
	b->DestBlend = D3D12_BLEND_INV_SRC_ALPHA;
	b->BlendOp = D3D12_BLEND_OP_ADD;
	b->SrcBlendAlpha = D3D12_BLEND_ONE;
	b->DestBlendAlpha = D3D12_BLEND_INV_SRC_ALPHA;
	b->BlendOpAlpha = D3D12_BLEND_OP_ADD;
	b->RenderTargetWriteMask = D3D12_COLOR_WRITE_ENABLE_RED | D3D12_COLOR_WRITE_ENABLE_GREEN | D3D12_COLOR_WRITE_ENABLE_BLUE;
	d.SampleMask = UINT_MAX;
	d.RasterizerState.FillMode = D3D12_FILL_MODE_SOLID;
	d.RasterizerState.CullMode = D3D12_CULL_MODE_NONE;
	d.RasterizerState.DepthClipEnable = TRUE;
	d.InputLayout.pInputElementDescs = il;
	d.InputLayout.NumElements = sizeof il / sizeof il[0];
	d.PrimitiveTopologyType = D3D12_PRIMITIVE_TOPOLOGY_TYPE_TRIANGLE;
	d.NumRenderTargets = 1;
	d.RTVFormats[0] = fmt;
	d.SampleDesc.Count = 1;
	HRESULT hr = ID3D12Device_CreateGraphicsPipelineState(g.dev, &d, &IID_ID3D12PipelineState, (void **)&g.pso);
	if (FAILED(hr)) {
		plog("pipeline for format %d failed (%08lx)", fmt, (unsigned long)hr);
		return 0;
	}
	g.pso_fmt = fmt;
	plog("pipeline for back buffer format %d", fmt);
	return 1;
}

static const struct font_glyph *glyph(char c) {
	for (size_t i = 0; i < sizeof font_glyphs / sizeof font_glyphs[0]; i++)
		if (font_glyphs[i].c == c)
			return &font_glyphs[i];
	return NULL;
}

// text appends quads for s centred at (cx, baseline y), height px.
static int text(struct vert *v, int n, const char *s, float cx, float y, float px, const float fill[4],
		const float edge[4]) {
	float k = px / FONT_PX, w = 0;
	for (const char *c = s; *c; c++) {
		const struct font_glyph *gl = glyph(*c);
		if (gl)
			w += gl->advance * k;
	}
	float x = cx - w / 2;
	for (const char *c = s; *c && n + 6 <= MAXV; c++) {
		const struct font_glyph *gl = glyph(*c);
		if (!gl)
			continue;
		float x0 = x + gl->xoff * k, y0 = y + gl->yoff * k, x1 = x0 + gl->w * k, y1 = y0 + gl->h * k;
		float u0 = (float)gl->x / FONT_W, v0 = (float)gl->y / FONT_H, u1 = (float)(gl->x + gl->w) / FONT_W,
		      v1 = (float)(gl->y + gl->h) / FONT_H;
		struct vert q[4] = {{x0, y0, u0, v0}, {x1, y0, u1, v0}, {x0, y1, u0, v1}, {x1, y1, u1, v1}};
		static const int idx[6] = {0, 1, 2, 2, 1, 3};
		for (int j = 0; j < 6; j++) {
			v[n] = q[idx[j]];
			memcpy(v[n].fill, fill, 16);
			memcpy(v[n].edge, edge, 16);
			n++;
		}
		x += gl->advance * k;
	}
	return n;
}

// project maps a world point to pixels; 0 when it is behind the camera.
static int project(const float m[16], float vfov, float aspect, const float p[3], float w, float h, float *sx,
		   float *sy, float *depth) {
	float d[3] = {p[0] - m[12], p[1] - m[13], p[2] - m[14]};
	float z = d[0] * m[0] + d[1] * m[1] + d[2] * m[2];   // forward
	float x = -(d[0] * m[4] + d[1] * m[5] + d[2] * m[6]); // right
	float y = d[0] * m[8] + d[1] * m[9] + d[2] * m[10];  // up
	if (z < 20)
		return 0;
	float t = tanf(vfov / 2);
	*sx = (x / (z * t * aspect) + 1) / 2 * w;
	*sy = (1 - y / (z * t)) / 2 * h;
	*depth = z;
	return 1;
}

// build fills v with this frame's numbers and returns the vertex count.
static int build(struct vert *v, float w, float h) {
	DWORD64 cam = 0;
	float m[16], vfov, aspect;
	if (!safe_read(cam_global, &cam, 8) || !cam || !safe_read(cam + CAM_MATRIX, m, sizeof m) ||
	    !safe_read(cam + CAM_VFOV, &vfov, 4) || !safe_read(cam + CAM_ASPECT, &aspect, 4))
		return 0;
	if (vfov < 0.01f || vfov > 3)
		return 0;
	if (aspect < 0.1f)
		aspect = w / h;
	double t = now_s();
	float s = h / 1080;
	int n = 0;
	AcquireSRWLockShared(&nums_lock);
	for (int i = 0; i < NNUM; i++) {
		struct num *e = &nums[i];
		float age = (float)(t - e->start) / cfg.duration;
		if (!e->ent || age < 0 || age >= 1)
			continue;
		float p[3] = {e->pos[0], e->pos[1], e->pos[2] + (e->taken ? cfg.height * 0.6f : cfg.height)};
		float x, y, z;
		if (!project(m, vfov, aspect, p, w, h, &x, &y, &z))
			continue;
		// smaller with distance (full size up to 5 m, half at 20 m and beyond)
		float dist = z / 500 < 1 ? 1 : z / 500;
		float px = cfg.size * s * (dist > 4 ? 0.5f : 1 / sqrtf(dist));
		float pop = age < 0.08f ? 1.35f - 0.35f * age / 0.08f : 1; // brief pop on each hit
		float a = age < 0.6f ? 1 : 1 - (age - 0.6f) / 0.4f;
		y -= cfg.rise * s * age;
		float fill[4] = {1, 1, 1, a}, edge[4] = {0, 0, 0, 0.85f * a};
		if (e->kill)
			fill[0] = 1, fill[1] = 0.25f, fill[2] = 0.2f, px *= 1.25f;
		else if (e->taken)
			fill[0] = 1, fill[1] = 0.55f, fill[2] = 0.45f, px *= 0.8f;
		char buf[16];
		snprintf(buf, sizeof buf, "%d", (int)(e->amount + 0.5f));
		n = text(v, n, buf, x, y, px * pop, fill, edge);
	}
	ReleaseSRWLockShared(&nums_lock);
	return n;
}

static void barrier(ID3D12Resource *r, D3D12_RESOURCE_STATES from, D3D12_RESOURCE_STATES to) {
	D3D12_RESOURCE_BARRIER b = {D3D12_RESOURCE_BARRIER_TYPE_TRANSITION};
	b.Transition.pResource = r;
	b.Transition.Subresource = D3D12_RESOURCE_BARRIER_ALL_SUBRESOURCES;
	b.Transition.StateBefore = from;
	b.Transition.StateAfter = to;
	ID3D12GraphicsCommandList_ResourceBarrier(g.list, 1, &b);
}

EXPORT void gm_present(IDXGISwapChain *sc, ID3D12CommandQueue *queue) {
	load_ini();
	if (g.failed || !queue || !cfg.enabled || !cam_global)
		return;
	if (!g.dev && !init(queue)) {
		release_all();
		g.failed = 1;
		return;
	}
	if (queue != g.queue)
		return;
	if (sc != g.sc) {
		RELEASE(g.sc3);
		g.sc = NULL;
		if (FAILED(IDXGISwapChain_QueryInterface(sc, &IID_IDXGISwapChain3, (void **)&g.sc3)))
			return;
		g.sc = sc;
	}
	DXGI_SWAP_CHAIN_DESC desc;
	if (FAILED(IDXGISwapChain_GetDesc(sc, &desc)) || !desc.BufferDesc.Width || !desc.BufferDesc.Height)
		return;
	float w = (float)desc.BufferDesc.Width, h = (float)desc.BufferDesc.Height;
	UINT bi = IDXGISwapChain3_GetCurrentBackBufferIndex(g.sc3) % NFRAMES;
	if (ID3D12Fence_GetCompletedValue(g.fence) < g.alloc_fence[bi]) {
		ID3D12Fence_SetEventOnCompletion(g.fence, g.alloc_fence[bi], g.event);
		WaitForSingleObject(g.event, 100);
		if (ID3D12Fence_GetCompletedValue(g.fence) < g.alloc_fence[bi])
			return;
	}
	struct vert *v = g.vb_map + bi * MAXV;
	int n = build(v, w, h);
	if (!n && g.font_ready)
		return; // nothing to draw: no GPU work at all
	if (!make_pso(desc.BufferDesc.Format)) {
		g.failed = 1;
		return;
	}
	ID3D12Resource *bb = NULL;
	if (FAILED(IDXGISwapChain_GetBuffer(sc, bi, &IID_ID3D12Resource, (void **)&bb)))
		return;
	D3D12_CPU_DESCRIPTOR_HANDLE rtv = ID3D12DescriptorHeap_GetCPUDescriptorHandleForHeapStart(g.rtv);
	rtv.ptr += (SIZE_T)bi * g.rtv_step;
	ID3D12Device_CreateRenderTargetView(g.dev, bb, NULL, rtv);

	ID3D12CommandAllocator_Reset(g.alloc[bi]);
	ID3D12GraphicsCommandList_Reset(g.list, g.alloc[bi], g.pso);
	if (!g.font_ready) {
		D3D12_TEXTURE_COPY_LOCATION dst = {g.font, D3D12_TEXTURE_COPY_TYPE_SUBRESOURCE_INDEX};
		D3D12_TEXTURE_COPY_LOCATION src = {g.font_upload, D3D12_TEXTURE_COPY_TYPE_PLACED_FOOTPRINT};
		src.PlacedFootprint.Footprint.Format = DXGI_FORMAT_R8G8_UNORM;
		src.PlacedFootprint.Footprint.Width = FONT_W;
		src.PlacedFootprint.Footprint.Height = FONT_H;
		src.PlacedFootprint.Footprint.Depth = 1;
		src.PlacedFootprint.Footprint.RowPitch = FONT_W * 2;
		ID3D12GraphicsCommandList_CopyTextureRegion(g.list, &dst, 0, 0, 0, &src, NULL);
		barrier(g.font, D3D12_RESOURCE_STATE_COPY_DEST, D3D12_RESOURCE_STATE_PIXEL_SHADER_RESOURCE);
		g.font_ready = 1;
	}
	if (n) {
		barrier(bb, D3D12_RESOURCE_STATE_PRESENT, D3D12_RESOURCE_STATE_RENDER_TARGET);
		ID3D12GraphicsCommandList_OMSetRenderTargets(g.list, 1, &rtv, FALSE, NULL);
		D3D12_VIEWPORT vp = {0, 0, w, h, 0, 1};
		D3D12_RECT sr = {0, 0, (LONG)w, (LONG)h};
		ID3D12GraphicsCommandList_RSSetViewports(g.list, 1, &vp);
		ID3D12GraphicsCommandList_RSSetScissorRects(g.list, 1, &sr);
		ID3D12GraphicsCommandList_SetGraphicsRootSignature(g.list, g.rs);
		ID3D12GraphicsCommandList_SetDescriptorHeaps(g.list, 1, &g.srv);
		float inv[2] = {1 / w, 1 / h};
		ID3D12GraphicsCommandList_SetGraphicsRoot32BitConstants(g.list, 0, 2, inv, 0);
		ID3D12GraphicsCommandList_SetGraphicsRootDescriptorTable(
		    g.list, 1, ID3D12DescriptorHeap_GetGPUDescriptorHandleForHeapStart(g.srv));
		ID3D12GraphicsCommandList_IASetPrimitiveTopology(g.list, D3D_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
		D3D12_VERTEX_BUFFER_VIEW vbv = {ID3D12Resource_GetGPUVirtualAddress(g.vb) + (UINT64)bi * MAXV * sizeof(struct vert),
						(UINT)(n * sizeof(struct vert)), sizeof(struct vert)};
		ID3D12GraphicsCommandList_IASetVertexBuffers(g.list, 0, 1, &vbv);
		ID3D12GraphicsCommandList_DrawInstanced(g.list, n, 1, 0, 0);
		barrier(bb, D3D12_RESOURCE_STATE_RENDER_TARGET, D3D12_RESOURCE_STATE_PRESENT);
	}
	ID3D12GraphicsCommandList_Close(g.list);
	ID3D12CommandList *lists[1] = {(ID3D12CommandList *)g.list};
	ID3D12CommandQueue_ExecuteCommandLists(g.queue, 1, lists);
	ID3D12CommandQueue_Signal(g.queue, g.fence, ++g.fence_n);
	g.alloc_fence[bi] = g.fence_n;
	ID3D12Resource_Release(bb);
}

EXPORT void gm_resize(IDXGISwapChain *sc) {
	(void)sc;
	wait_idle(); // the back buffers may still be in use by our last draw
}

EXPORT void gm_unload(void) { release_all(); }
