// screenprobe — S0 spike for screen recording (docs/screen.md).
//
// Two modes, and NEITHER writes pixels anywhere. Every frame is read back to
// measure the cost, reduced to numbers, and dropped. What it prints is counts,
// timings and a map of WHERE the window changed — never what it showed.
//
//   screenprobe
//     Self-test (part 1). Captures a window this program creates and repaints
//     once a second, so change times are known. Answers: is SystemRelativeTime
//     the performance-counter clock audio is stamped with; are frames delivered
//     while nothing changes; what minimising and closing do; readback cost.
//
//   screenprobe --app NAME [--seconds N] [--hwnd 0xHEX]
//     A real window (part 2), chosen like `minutes --app`: the visible
//     top-level windows of processes whose name contains NAME. Refuses when
//     none or more than one match and lists them; --hwnd picks one. Answers:
//     how often a meeting window changes, how much of it changes at a time —
//     a new slide repaints most of the window, camera tiles keep repainting the
//     same small regions — whether GPU-rendered content comes back black, what
//     happens to the capture on a resize, a minimise, or a share popping out
//     into another window, and readback cost at the window's real size.

#define NOMINMAX  // windows.h's min/max macros break std::min/std::max
#include <windows.h>
#include <d3d11.h>
#include <dxgi1_2.h>
#include <tlhelp32.h>
#include <algorithm>
#include <atomic>
#include <cstdio>
#include <cstdlib>
#include <mutex>
#include <string>
#include <vector>

#include <winrt/Windows.Foundation.h>
#include <winrt/Windows.Foundation.Metadata.h>
#include <winrt/Windows.Graphics.Capture.h>
#include <winrt/Windows.Graphics.DirectX.h>
#include <winrt/Windows.Graphics.DirectX.Direct3D11.h>
#include <windows.graphics.capture.interop.h>
#include <windows.graphics.directx.direct3d11.interop.h>

#pragma comment(lib, "d3d11.lib")
#pragma comment(lib, "dxgi.lib")
#pragma comment(lib, "windowsapp.lib")
#pragma comment(lib, "user32.lib")
#pragma comment(lib, "gdi32.lib")

using namespace winrt;
using namespace winrt::Windows::Graphics::Capture;
using namespace winrt::Windows::Graphics::DirectX;
using namespace winrt::Windows::Graphics::DirectX::Direct3D11;

static LARGE_INTEGER g_freq;
static int64_t now100() {
    LARGE_INTEGER c;
    QueryPerformanceCounter(&c);
    return (int64_t)((c.QuadPart / g_freq.QuadPart) * 10000000LL +
                     (c.QuadPart % g_freq.QuadPart) * 10000000LL / g_freq.QuadPart);
}

static void summarise(const char* label, std::vector<int64_t> v) {
    if (v.empty()) {
        printf("    %-10s n=0\n", label);
        return;
    }
    std::sort(v.begin(), v.end());
    auto ms = [](int64_t t) { return t / 10000.0; };
    printf("    %-10s n=%zu  min %.3f ms  median %.3f ms  p95 %.3f ms  max %.3f ms\n", label, v.size(),
           ms(v.front()), ms(v[v.size() / 2]), ms(v[v.size() * 95 / 100]), ms(v.back()));
}

// ---------------------------------------------------------------------------
// Frame analysis, shared by both modes.

// The window is divided into a coarse grid, and each frame is reduced to which
// cells changed since the previous frame. That is the measurement part 2 is
// for: a slide change repaints most cells at once, camera tiles repaint the
// same few cells over and over, and the stills design depends on how cleanly
// those two separate in a real meeting window.
static const int GW = 16, GH = 9;
// Every pixel. Measured: sampling every 4th pixel missed a digit changing on
// every frame for ten seconds, because a 1-pixel text stroke falls between
// samples — and small text in a shared editor is drawn exactly that thin.
static const int STRIDE = 1;
// A cell changed when at least CELL_SAMPLES of its samples moved by more than
// CELL_DELTA. Not a mean over the cell: measured, a mean misses a single digit
// changing, because one glyph is a few samples out of a hundred and averages
// away — and a line typed into shared code is exactly that size.
static const int CELL_DELTA = 24;   // |Δluma|, 0-255
static const int CELL_SAMPLES = 2;
static const double LARGE = 0.5;    // fraction of cells changed for a frame to count as a large change

struct Analysis {
    std::vector<uint8_t> prevLuma;  // sampled luma of the previous frame
    UINT pw = 0, ph = 0;            // sampled grid dimensions it was taken at
    int frames = 0, none = 0, local = 0, large = 0, black = 0, unchangedBytes = 0;
    int activity[GH][GW] = {};      // how many frames each cell changed in
    std::vector<double> largeAt;    // seconds since start, for large changes
    std::vector<int64_t> clockDelta, readback, gaps;
    int64_t lastStamp = 0;
    UINT lastW = 0, lastH = 0;
    int resizes = 0;
};

// analyse reduces one mapped frame. Returns the fraction of cells changed, or
// -1 for the first frame (nothing to compare with).
static double analyse(Analysis& a, const uint8_t* data, UINT pitch, UINT w, UINT h) {
    UINT sw = w / STRIDE, sh = h / STRIDE;
    std::vector<uint8_t> luma(sw * sh);
    uint64_t total = 0;
    for (UINT y = 0; y < sh; y++) {
        const uint32_t* row = (const uint32_t*)(data + (size_t)(y * STRIDE) * pitch);
        for (UINT x = 0; x < sw; x++) {
            uint32_t p = row[x * STRIDE];  // BGRA
            uint32_t b = p & 0xff, g = (p >> 8) & 0xff, r = (p >> 16) & 0xff;
            uint8_t l = (uint8_t)((r * 77 + g * 150 + b * 29) >> 8);
            luma[y * sw + x] = l;
            total += l;
        }
    }
    // A capture of GPU-rendered content that failed comes back black rather
    // than as an error, so it has to be looked for.
    if (sw && sh && total / ((uint64_t)sw * sh) < 3) a.black++;

    double frac = -1;
    if (a.pw == sw && a.ph == sh && !a.prevLuma.empty()) {
        int changedCells = 0;
        for (int gy = 0; gy < GH; gy++) {
            for (int gx = 0; gx < GW; gx++) {
                UINT x0 = sw * gx / GW, x1 = sw * (gx + 1) / GW;
                UINT y0 = sh * gy / GH, y1 = sh * (gy + 1) / GH;
                int moved = 0;
                for (UINT y = y0; y < y1; y++)
                    for (UINT x = x0; x < x1; x++) {
                        int d = (int)luma[y * sw + x] - (int)a.prevLuma[y * sw + x];
                        if (d > CELL_DELTA || d < -CELL_DELTA) moved++;
                    }
                if (moved >= CELL_SAMPLES) {
                    changedCells++;
                    a.activity[gy][gx]++;
                }
            }
        }
        frac = (double)changedCells / (GW * GH);
        if (changedCells == 0) a.none++;
        else if (frac >= LARGE) a.large++;
        else a.local++;
    }
    a.prevLuma.swap(luma);
    a.pw = sw;
    a.ph = sh;
    return frac;
}

static void printActivity(const Analysis& a) {
    int mx = 0;
    for (auto& r : a.activity)
        for (int v : r) mx = std::max(mx, v);
    printf("\n  where it changed (16x9 grid of the window; 0 = never, 9 = most often, of %d changes max):\n", mx);
    for (int gy = 0; gy < GH; gy++) {
        printf("    ");
        for (int gx = 0; gx < GW; gx++) {
            int v = a.activity[gy][gx];
            printf("%c", v == 0 ? '.' : (char)('0' + std::min(9, (v * 9 + mx - 1) / std::max(1, mx))));
        }
        printf("\n");
    }
}

// ---------------------------------------------------------------------------
// Capture plumbing.

struct Capture {
    com_ptr<ID3D11Device> d3d;
    com_ptr<ID3D11DeviceContext> ctx;
    IDirect3DDevice device{nullptr};
    GraphicsCaptureItem item{nullptr};
    Direct3D11CaptureFramePool pool{nullptr};
    GraphicsCaptureSession session{nullptr};
    com_ptr<ID3D11Texture2D> staging;
    std::atomic<bool> closed{false};
    winrt::Windows::Graphics::SizeInt32 poolSize{};
};

static bool setup(Capture& c, HWND hwnd) {
    D3D_FEATURE_LEVEL fl;
    HRESULT hr = D3D11CreateDevice(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr,
                                   D3D11_CREATE_DEVICE_BGRA_SUPPORT, nullptr, 0, D3D11_SDK_VERSION,
                                   c.d3d.put(), &fl, c.ctx.put());
    if (FAILED(hr)) {
        printf("ERROR D3D11CreateDevice 0x%08lx\n", hr);
        return false;
    }
    com_ptr<IDXGIDevice> dxgi = c.d3d.as<IDXGIDevice>();
    com_ptr<IDXGIAdapter> adapter;
    dxgi->GetAdapter(adapter.put());
    DXGI_ADAPTER_DESC ad;
    adapter->GetDesc(&ad);
    printf("adapter %ls\n", ad.Description);

    com_ptr<::IInspectable> insp;
    check_hresult(CreateDirect3D11DeviceFromDXGIDevice(dxgi.get(), insp.put()));
    c.device = insp.as<IDirect3DDevice>();

    auto interop = get_activation_factory<GraphicsCaptureItem, IGraphicsCaptureItemInterop>();
    hr = interop->CreateForWindow(hwnd, guid_of<GraphicsCaptureItem>(), put_abi(c.item));
    if (FAILED(hr)) {
        printf("ERROR CreateForWindow 0x%08lx — the window may not be capturable\n", hr);
        return false;
    }
    c.poolSize = c.item.Size();
    printf("item %dx%d\n", c.poolSize.Width, c.poolSize.Height);
    c.item.Closed([&c](auto&&, auto&&) { c.closed = true; });
    c.pool = Direct3D11CaptureFramePool::CreateFreeThreaded(
        c.device, DirectXPixelFormat::B8G8R8A8UIntNormalized, 2, c.poolSize);
    c.session = c.pool.CreateCaptureSession(c.item);

    using winrt::Windows::Foundation::Metadata::ApiInformation;
    if (ApiInformation::IsPropertyPresent(L"Windows.Graphics.Capture.GraphicsCaptureSession",
                                          L"IsBorderRequired"))
        printf("IsBorderRequired (default, left on) %d\n", (int)c.session.IsBorderRequired());
    return true;
}

// readFrame copies a frame to CPU memory and hands it to fn. Returns the
// readback cost in 100ns units, or -1.
template <class F>
static int64_t readFrame(Capture& c, Direct3D11CaptureFrame const& frame, F fn) {
    int64_t t0 = now100();
    auto access = frame.Surface().as<::Windows::Graphics::DirectX::Direct3D11::IDirect3DDxgiInterfaceAccess>();
    com_ptr<ID3D11Texture2D> tex;
    check_hresult(access->GetInterface(guid_of<ID3D11Texture2D>(), tex.put_void()));
    D3D11_TEXTURE2D_DESC desc;
    tex->GetDesc(&desc);
    if (c.staging) {
        D3D11_TEXTURE2D_DESC cur;
        c.staging->GetDesc(&cur);
        if (cur.Width != desc.Width || cur.Height != desc.Height) c.staging = nullptr;
    }
    if (!c.staging) {
        D3D11_TEXTURE2D_DESC sd = desc;
        sd.Usage = D3D11_USAGE_STAGING;
        sd.BindFlags = 0;
        sd.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
        sd.MiscFlags = 0;
        check_hresult(c.d3d->CreateTexture2D(&sd, nullptr, c.staging.put()));
    }
    c.ctx->CopyResource(c.staging.get(), tex.get());
    D3D11_MAPPED_SUBRESOURCE map;
    if (FAILED(c.ctx->Map(c.staging.get(), 0, D3D11_MAP_READ, 0, &map))) return -1;
    // Only the content area: a frame texture can be larger than the window.
    auto cs = frame.ContentSize();
    UINT w = std::min<UINT>(desc.Width, (UINT)cs.Width), h = std::min<UINT>(desc.Height, (UINT)cs.Height);
    fn((const uint8_t*)map.pData, map.RowPitch, w, h);
    c.ctx->Unmap(c.staging.get(), 0);
    return now100() - t0;
}

// ---------------------------------------------------------------------------
// Part 2: a real window.

struct Candidate {
    HWND hwnd;
    DWORD pid;
    std::string exe, title;
    RECT r;
};

static std::string lower(std::string s) {
    for (auto& ch : s) ch = (char)tolower((unsigned char)ch);
    return s;
}

static std::vector<Candidate> findWindows(const std::string& want) {
    std::vector<std::pair<DWORD, std::string>> procs;
    HANDLE snap = CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS, 0);
    PROCESSENTRY32W pe{sizeof pe};
    if (Process32FirstW(snap, &pe)) {
        do {
            char name[MAX_PATH];
            WideCharToMultiByte(CP_UTF8, 0, pe.szExeFile, -1, name, sizeof name, nullptr, nullptr);
            if (lower(name).find(lower(want)) != std::string::npos) procs.push_back({pe.th32ProcessID, name});
        } while (Process32NextW(snap, &pe));
    }
    CloseHandle(snap);

    struct Ctx {
        std::vector<std::pair<DWORD, std::string>>* procs;
        std::vector<Candidate> out;
    } ctx{&procs, {}};
    EnumWindows(
        [](HWND h, LPARAM lp) -> BOOL {
            auto* c = (Ctx*)lp;
            if (!IsWindowVisible(h) || GetWindow(h, GW_OWNER)) return TRUE;
            RECT r;
            GetWindowRect(h, &r);
            if (r.right - r.left < 200 || r.bottom - r.top < 150) return TRUE;  // tool windows, tray stubs
            DWORD pid;
            GetWindowThreadProcessId(h, &pid);
            for (auto& p : *c->procs)
                if (p.first == pid) {
                    wchar_t wt[256];
                    GetWindowTextW(h, wt, 256);
                    char t[512];
                    WideCharToMultiByte(CP_UTF8, 0, wt, -1, t, sizeof t, nullptr, nullptr);
                    c->out.push_back({h, pid, p.second, t, r});
                }
            return TRUE;
        },
        (LPARAM)&ctx);
    return ctx.out;
}

static int runApp(const std::string& app, int seconds, HWND forced) {
    HWND target = forced;
    if (!target) {
        auto cands = findWindows(app);
        if (cands.size() != 1) {
            printf(cands.empty() ? "REFUSED: no visible window belongs to a process matching \"%s\".\n"
                                 : "REFUSED: more than one window matches \"%s\". Pick one with --hwnd:\n",
                   app.c_str());
            for (auto& c : cands)
                printf("  --hwnd 0x%llx  %s (pid %lu)  %ldx%ld  \"%s\"\n", (unsigned long long)(uintptr_t)c.hwnd,
                       c.exe.c_str(), c.pid, c.r.right - c.r.left, c.r.bottom - c.r.top, c.title.c_str());
            return 2;
        }
        target = cands[0].hwnd;
        printf("window: %s (pid %lu) \"%s\"\n", cands[0].exe.c_str(), cands[0].pid, cands[0].title.c_str());
    }

    Capture c;
    if (!setup(c, target)) return 1;
    Analysis a;
    std::mutex mu;
    int64_t start = now100();

    c.pool.FrameArrived([&](Direct3D11CaptureFramePool const& sender, auto&&) {
        auto frame = sender.TryGetNextFrame();
        if (!frame) return;
        int64_t arrived = now100();
        int64_t stamp = frame.SystemRelativeTime().count();
        std::lock_guard<std::mutex> lk(mu);
        // The window changed size: the pool must be rebuilt at the new size or
        // frames are clipped. Counted, because a share that resizes or pops
        // out is one of the things this is here to observe.
        auto cs = frame.ContentSize();
        if (cs.Width != c.poolSize.Width || cs.Height != c.poolSize.Height) {
            a.resizes++;
            printf("  t=%.1fs window resized to %dx%d\n", (arrived - start) / 1e7, cs.Width, cs.Height);
            c.poolSize = cs;
            c.pool.Recreate(c.device, DirectXPixelFormat::B8G8R8A8UIntNormalized, 2, cs);
        }
        double frac = -1;
        int64_t cost = readFrame(c, frame, [&](const uint8_t* d, UINT pitch, UINT w, UINT h) {
            frac = analyse(a, d, pitch, w, h);
        });
        a.frames++;
        a.clockDelta.push_back(arrived - stamp);
        if (cost >= 0) a.readback.push_back(cost);
        if (a.lastStamp) a.gaps.push_back(stamp - a.lastStamp);
        a.lastStamp = stamp;
        if (frac >= LARGE) a.largeAt.push_back((arrived - start) / 1e7);
    });

    c.session.StartCapture();
    printf("capturing for %d s — nothing is saved; Ctrl-C to stop early\n", seconds);

    int lastReport = 0, lastFrames = 0, lastLarge = 0, lastLocal = 0;
    while (true) {
        // A message pump, not a plain sleep: measured, GraphicsCaptureItem.
        // Closed never fired for a window closed mid-capture while this thread
        // only slept, and fired in the self-test, whose thread pumps messages.
        MsgWaitForMultipleObjects(0, nullptr, FALSE, 200, QS_ALLINPUT);
        MSG msg;
        while (PeekMessageW(&msg, nullptr, 0, 0, PM_REMOVE)) {
            TranslateMessage(&msg);
            DispatchMessageW(&msg);
        }
        int el = (int)((now100() - start) / 10000000);
        bool done = el >= seconds || c.closed;
        if (el / 10 > lastReport / 10 || done) {
            std::lock_guard<std::mutex> lk(mu);
            int64_t maxGap = 0;
            for (auto g : a.gaps) maxGap = std::max(maxGap, g);
            printf("  t=%3ds  frames %4d (+%d)  large %d (+%d)  local %d (+%d)  black %d\n", el, a.frames,
                   a.frames - lastFrames, a.large, a.large - lastLarge, a.local, a.local - lastLocal, a.black);
            lastFrames = a.frames, lastLarge = a.large, lastLocal = a.local, lastReport = el;
        }
        if (done) break;
    }
    bool closed = c.closed;
    c.session.Close();
    c.pool.Close();

    std::lock_guard<std::mutex> lk(mu);
    double span = (now100() - start) / 1e7;
    printf("\n== %d frames in %.0f s (%.1f/s): unchanged %d, local change %d, large change %d, black %d\n",
           a.frames, span, a.frames / span, a.none, a.local, a.large, a.black);
    printf("   window closed during capture: %d   resizes: %d\n", (int)closed, a.resizes);
    summarise("clock", a.clockDelta);
    summarise("readback", a.readback);
    std::vector<int64_t> bigGaps;
    for (auto g : a.gaps)
        if (g > 20000000) bigGaps.push_back(g);
    summarise("gaps>2s", bigGaps);
    printActivity(a);
    printf("\n  large changes at (s):");
    for (size_t i = 0; i < a.largeAt.size() && i < 60; i++) printf(" %.1f", a.largeAt[i]);
    if (a.largeAt.size() > 60) printf(" … (%zu total)", a.largeAt.size());
    printf("\n");
    return 0;
}

// ---------------------------------------------------------------------------
// Part 1: self-test against a window this program owns.

enum Phase { CHANGING, IDLE, MINIMISED, RESTORED, CLOSING, NPHASE };
static const char* kPhase[] = {"changing", "idle", "minimised", "restored", "closing"};

struct Stats {
    int frames = 0, changed = 0;
    std::vector<int64_t> clockDelta;  // arrival QPC - SystemRelativeTime, 100ns
    std::vector<int64_t> latency;     // frame SystemRelativeTime - last repaint, 100ns
    std::vector<int64_t> readback;    // readback cost, 100ns
};

static std::mutex g_mu;
static Stats g_stats[NPHASE];
static std::atomic<int> g_phase{CHANGING};
static std::atomic<int64_t> g_lastPaint{0};
static int g_counter = 0;
static bool g_changing = true;

static LRESULT CALLBACK WndProc(HWND h, UINT m, WPARAM w, LPARAM l) {
    switch (m) {
    case WM_TIMER:
        if (g_changing) {
            g_counter++;
            InvalidateRect(h, nullptr, TRUE);
        }
        return 0;
    case WM_PAINT: {
        PAINTSTRUCT ps;
        HDC dc = BeginPaint(h, &ps);
        char buf[64];
        int n = snprintf(buf, sizeof buf, "minutes screenprobe  %d", g_counter);
        RECT r;
        GetClientRect(h, &r);
        DrawTextA(dc, buf, n, &r, DT_CENTER | DT_VCENTER | DT_SINGLELINE);
        EndPaint(h, &ps);
        GdiFlush();
        g_lastPaint = now100();
        return 0;
    }
    case WM_DESTROY:
        PostQuitMessage(0);
        return 0;
    }
    return DefWindowProcW(h, m, w, l);
}

static int runSelfTest() {
    WNDCLASSW wc{};
    wc.lpfnWndProc = WndProc;
    wc.hInstance = GetModuleHandleW(nullptr);
    wc.lpszClassName = L"MinutesScreenProbe";
    wc.hbrBackground = (HBRUSH)GetStockObject(WHITE_BRUSH);
    wc.hCursor = LoadCursor(nullptr, IDC_ARROW);
    RegisterClassW(&wc);
    HWND hwnd = CreateWindowExW(0, wc.lpszClassName, L"minutes screenprobe (S0 spike)",
                                WS_OVERLAPPEDWINDOW | WS_VISIBLE, 100, 100, 640, 360, nullptr,
                                nullptr, wc.hInstance, nullptr);
    if (!hwnd) {
        printf("ERROR CreateWindow %lu\n", GetLastError());
        return 1;
    }
    UpdateWindow(hwnd);

    Capture c;
    if (!setup(c, hwnd)) return 1;
    uint64_t lastSum = 0;

    c.pool.FrameArrived([&](Direct3D11CaptureFramePool const& sender, auto&&) {
        auto frame = sender.TryGetNextFrame();
        if (!frame) return;
        int64_t arrived = now100();
        int64_t stamp = frame.SystemRelativeTime().count();
        int ph = g_phase;
        uint64_t sum = 0;
        int64_t cost = readFrame(c, frame, [&](const uint8_t* d, UINT pitch, UINT w, UINT h) {
            for (UINT y = 0; y < h; y += 4) {
                const uint32_t* row = (const uint32_t*)(d + (size_t)y * pitch);
                for (UINT x = 0; x < w; x += 4) sum = sum * 1099511628211ULL + row[x];
            }
        });
        bool changed = sum != lastSum;
        lastSum = sum;

        std::lock_guard<std::mutex> lk(g_mu);
        Stats& s = g_stats[ph];
        s.frames++;
        if (changed) s.changed++;
        s.clockDelta.push_back(arrived - stamp);
        int64_t paint = g_lastPaint;
        if (changed && paint && stamp >= paint) s.latency.push_back(stamp - paint);
        if (cost >= 0) s.readback.push_back(cost);
    });

    c.session.StartCapture();
    printf("capture started\n");

    // Schedule, in seconds: 0-10 changing every 1 s, 10-20 idle, 20-25
    // minimised (still changing), 25-30 restored and changing, then close.
    SetTimer(hwnd, 1, 1000, nullptr);
    int64_t start = now100();
    auto at = [&](double s) { return start + (int64_t)(s * 1e7); };
    int stage = 0;
    MSG msg;
    bool running = true;
    while (running) {
        while (PeekMessageW(&msg, nullptr, 0, 0, PM_REMOVE)) {
            if (msg.message == WM_QUIT) running = false;
            TranslateMessage(&msg);
            DispatchMessageW(&msg);
        }
        int64_t t = now100();
        if (stage == 0 && t >= at(10)) { g_changing = false; g_phase = IDLE; stage = 1; }
        if (stage == 1 && t >= at(20)) { g_changing = true; g_phase = MINIMISED; ShowWindow(hwnd, SW_MINIMIZE); stage = 2; }
        if (stage == 2 && t >= at(25)) { g_phase = RESTORED; ShowWindow(hwnd, SW_RESTORE); stage = 3; }
        if (stage == 3 && t >= at(30)) { g_phase = CLOSING; DestroyWindow(hwnd); stage = 4; }
        if (stage == 4 && t >= at(32)) running = false;
        Sleep(5);
    }

    c.session.Close();
    c.pool.Close();

    FILETIME cr, e, k, u;
    GetProcessTimes(GetCurrentProcess(), &cr, &e, &k, &u);
    auto ft = [](FILETIME f) { return ((ULARGE_INTEGER{f.dwLowDateTime, f.dwHighDateTime}).QuadPart) / 1e7; };
    printf("\nprocess CPU over ~32 s: user %.2f s, kernel %.2f s\n", ft(u), ft(k));
    printf("item Closed event fired: %d\n", (int)c.closed.load());

    std::lock_guard<std::mutex> lk(g_mu);
    for (int p = 0; p < NPHASE; p++) {
        Stats& s = g_stats[p];
        printf("\nphase %s: frames %d, content-changed %d\n", kPhase[p], s.frames, s.changed);
        summarise("clock", s.clockDelta);
        summarise("latency", s.latency);
        summarise("readback", s.readback);
    }
    return 0;
}

int main(int argc, char** argv) {
    init_apartment(apartment_type::multi_threaded);
    QueryPerformanceFrequency(&g_freq);
    setvbuf(stdout, nullptr, _IONBF, 0);  // live lines must reach a pipe as they happen
    printf("qpcFrequency %lld\n", (long long)g_freq.QuadPart);
    printf("GraphicsCaptureSession supported: %d\n", (int)GraphicsCaptureSession::IsSupported());

    std::string app;
    int seconds = 120;
    HWND forced = nullptr;
    for (int i = 1; i < argc; i++) {
        std::string a = argv[i];
        if (a == "--app" && i + 1 < argc) app = argv[++i];
        else if (a == "--seconds" && i + 1 < argc) seconds = atoi(argv[++i]);
        else if (a == "--hwnd" && i + 1 < argc) forced = (HWND)(uintptr_t)strtoull(argv[++i], nullptr, 16);
        else {
            printf("usage: screenprobe                                   self-test\n"
                   "       screenprobe --app NAME [--seconds N] [--hwnd 0xHEX]   a real window\n");
            return 2;
        }
    }
    if (app.empty() && !forced) return runSelfTest();
    return runApp(app, seconds, forced);
}
