// Swap chain hooks for plugins that draw (gm_present, gm_resize in
// native/plugin.h). A throwaway device and swap chain give the vtables of
// the DXGI and D3D12 implementations the game uses; their Present,
// Present1, ResizeBuffers, ResizeBuffers1 and ExecuteCommandLists entries
// are pointed here. The vtables are shared by every object of the class,
// so the game's own swap chain and queues land here too.
#define COBJMACROS
#define WIDL_C_INLINE_WRAPPERS
#include <initguid.h>
#include <windows.h>
#include <stddef.h>
#include <d3d12.h>
#include <dxgi1_4.h>

void plugins_present(void *sc, void *queue);
void plugins_resize(void *sc);

typedef HRESULT(STDMETHODCALLTYPE *present_fn)(IDXGISwapChain *, UINT, UINT);
typedef HRESULT(STDMETHODCALLTYPE *present1_fn)(IDXGISwapChain1 *, UINT, UINT, const DXGI_PRESENT_PARAMETERS *);
typedef HRESULT(STDMETHODCALLTYPE *resize_fn)(IDXGISwapChain *, UINT, UINT, UINT, DXGI_FORMAT, UINT);
typedef HRESULT(STDMETHODCALLTYPE *resize1_fn)(IDXGISwapChain3 *, UINT, UINT, UINT, DXGI_FORMAT, UINT, const UINT *,
					     IUnknown *const *);
typedef void(STDMETHODCALLTYPE *ecl_fn)(ID3D12CommandQueue *, UINT, ID3D12CommandList *const *);

static present_fn o_present;
static present1_fn o_present1;
static resize_fn o_resize;
static resize1_fn o_resize1;
static ecl_fn o_ecl;
static ID3D12CommandQueue *volatile game_queue;

static HRESULT STDMETHODCALLTYPE h_present(IDXGISwapChain *sc, UINT sync, UINT flags) {
	if (!(flags & DXGI_PRESENT_TEST))
		plugins_present(sc, game_queue);
	return o_present(sc, sync, flags);
}

static HRESULT STDMETHODCALLTYPE h_present1(IDXGISwapChain1 *sc, UINT sync, UINT flags,
					    const DXGI_PRESENT_PARAMETERS *pp) {
	if (!(flags & DXGI_PRESENT_TEST))
		plugins_present(sc, game_queue);
	return o_present1(sc, sync, flags, pp);
}

static HRESULT STDMETHODCALLTYPE h_resize(IDXGISwapChain *sc, UINT n, UINT w, UINT h, DXGI_FORMAT f, UINT flags) {
	plugins_resize(sc);
	return o_resize(sc, n, w, h, f, flags);
}

static HRESULT STDMETHODCALLTYPE h_resize1(IDXGISwapChain3 *sc, UINT n, UINT w, UINT h, DXGI_FORMAT f, UINT flags,
					   const UINT *mask, IUnknown *const *queues) {
	plugins_resize(sc);
	return o_resize1(sc, n, w, h, f, flags, mask, queues);
}

// h_ecl remembers the first direct queue the game submits work to.
static void STDMETHODCALLTYPE h_ecl(ID3D12CommandQueue *q, UINT n, ID3D12CommandList *const *lists) {
	if (!game_queue && ID3D12CommandQueue_GetDesc(q).Type == D3D12_COMMAND_LIST_TYPE_DIRECT) {
		ID3D12CommandQueue_AddRef(q);
		game_queue = q;
	}
	o_ecl(q, n, lists);
}

// patch_slot points vtable entry i at fn and returns the old entry.
static void *patch_slot(void **vtbl, int i, void *fn) {
	DWORD old;
	if (!VirtualProtect(&vtbl[i], sizeof(void *), PAGE_EXECUTE_READWRITE, &old))
		return NULL;
	void *prev = vtbl[i];
	if (prev != fn)
		InterlockedExchangePointer(&vtbl[i], fn);
	VirtualProtect(&vtbl[i], sizeof(void *), old, &old);
	return prev == fn ? NULL : prev;
}

#define VT(type, method) (int)(offsetof(type, method) / sizeof(void *))
#define VT_PRESENT VT(IDXGISwapChain3Vtbl, Present)
#define VT_RESIZE VT(IDXGISwapChain3Vtbl, ResizeBuffers)
#define VT_PRESENT1 VT(IDXGISwapChain3Vtbl, Present1)
#define VT_RESIZE1 VT(IDXGISwapChain3Vtbl, ResizeBuffers1)
#define VT_ECL VT(ID3D12CommandQueueVtbl, ExecuteCommandLists)

// present_install installs the hooks. Returns NULL or what failed.
const char *present_install(void) {
	static int done;
	if (done)
		return NULL;
	HMODULE d3d12 = LoadLibraryA("d3d12.dll"), dxgi = LoadLibraryA("dxgi.dll");
	if (!d3d12 || !dxgi)
		return "load d3d12.dll / dxgi.dll";
	PFN_D3D12_CREATE_DEVICE create_device = (PFN_D3D12_CREATE_DEVICE)(void *)GetProcAddress(d3d12, "D3D12CreateDevice");
	HRESULT(WINAPI * create_factory)(REFIID, void **) = (void *)GetProcAddress(dxgi, "CreateDXGIFactory1");
	if (!create_device || !create_factory)
		return "D3D12CreateDevice / CreateDXGIFactory1";

	WNDCLASSEXA wc = {sizeof wc, 0, DefWindowProcA, 0, 0, GetModuleHandleA(NULL), 0, 0, 0, 0, "gotmod-present", 0};
	RegisterClassExA(&wc);
	HWND wnd = CreateWindowExA(0, wc.lpszClassName, "", WS_OVERLAPPEDWINDOW, 0, 0, 64, 64, NULL, NULL, wc.hInstance, NULL);
	if (!wnd)
		return "CreateWindow";
	const char *err = NULL;
	ID3D12Device *dev = NULL;
	ID3D12CommandQueue *q = NULL;
	IDXGIFactory1 *fac = NULL;
	IDXGISwapChain *sc = NULL;
	IDXGISwapChain3 *sc3 = NULL;
	if (FAILED(create_device(NULL, D3D_FEATURE_LEVEL_11_0, &IID_ID3D12Device, (void **)&dev))) {
		err = "D3D12CreateDevice";
		goto out;
	}
	D3D12_COMMAND_QUEUE_DESC qd = {D3D12_COMMAND_LIST_TYPE_DIRECT};
	if (FAILED(ID3D12Device_CreateCommandQueue(dev, &qd, &IID_ID3D12CommandQueue, (void **)&q))) {
		err = "CreateCommandQueue";
		goto out;
	}
	if (FAILED(create_factory(&IID_IDXGIFactory1, (void **)&fac))) {
		err = "CreateDXGIFactory1";
		goto out;
	}
	DXGI_SWAP_CHAIN_DESC sd = {0};
	sd.BufferDesc.Width = 64;
	sd.BufferDesc.Height = 64;
	sd.BufferDesc.Format = DXGI_FORMAT_R8G8B8A8_UNORM;
	sd.SampleDesc.Count = 1;
	sd.BufferUsage = DXGI_USAGE_RENDER_TARGET_OUTPUT;
	sd.BufferCount = 2;
	sd.OutputWindow = wnd;
	sd.Windowed = TRUE;
	sd.SwapEffect = DXGI_SWAP_EFFECT_FLIP_DISCARD;
	if (FAILED(IDXGIFactory1_CreateSwapChain(fac, (IUnknown *)q, &sd, &sc))) {
		err = "CreateSwapChain";
		goto out;
	}
	if (FAILED(IDXGISwapChain_QueryInterface(sc, &IID_IDXGISwapChain3, (void **)&sc3))) {
		err = "IDXGISwapChain3";
		goto out;
	}
	void **vt = *(void ***)sc3, **qvt = *(void ***)q;
	o_ecl = (ecl_fn)patch_slot(qvt, VT_ECL, (void *)h_ecl);
	o_resize1 = (resize1_fn)patch_slot(vt, VT_RESIZE1, (void *)h_resize1);
	o_resize = (resize_fn)patch_slot(vt, VT_RESIZE, (void *)h_resize);
	o_present1 = (present1_fn)patch_slot(vt, VT_PRESENT1, (void *)h_present1);
	o_present = (present_fn)patch_slot(vt, VT_PRESENT, (void *)h_present);
	if (!o_ecl || !o_resize1 || !o_resize || !o_present1 || !o_present)
		err = "vtable patch";
	else
		done = 1;
out:
	if (sc3)
		IDXGISwapChain3_Release(sc3);
	if (sc)
		IDXGISwapChain_Release(sc);
	if (fac)
		IDXGIFactory1_Release(fac);
	if (q)
		ID3D12CommandQueue_Release(q);
	if (dev)
		ID3D12Device_Release(dev);
	DestroyWindow(wnd);
	return err;
}

// game_window_shown reports whether this process has a visible top-level
// window, i.e. the game has created its own swap chain or is about to.
static BOOL CALLBACK find_window(HWND w, LPARAM found) {
	DWORD pid;
	GetWindowThreadProcessId(w, &pid);
	if (pid == GetCurrentProcessId() && IsWindowVisible(w)) {
		*(int *)found = 1;
		return FALSE;
	}
	return TRUE;
}

int game_window_shown(void) {
	int found = 0;
	EnumWindows(find_window, (LPARAM)&found);
	return found;
}

_Static_assert(VT_PRESENT == 8 && VT_RESIZE == 13 && VT_PRESENT1 == 22 && VT_RESIZE1 == 39 && VT_ECL == 10, "vtable layout");
