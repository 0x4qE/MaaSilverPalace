#include "silver_cue.hpp"

#ifdef _WIN32

#ifndef NOMINMAX
#define NOMINMAX
#endif
#include <audioclient.h>
#include <audioclientactivationparams.h>
#include <mmdeviceapi.h>
#include <propsys.h>
#include <windows.h>

#include <atomic>
#include <cstring>
#include <vector>

#ifndef AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM
#define AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM 0x80000000
#endif
#ifndef AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY
#define AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY 0x08000000
#endif

namespace sp::cue {

namespace {

class ProcessLoopbackActivationHandler final : public IActivateAudioInterfaceCompletionHandler, public IAgileObject {
public:
    explicit ProcessLoopbackActivationHandler(uint32_t target_pid)
        : ready_event_(CreateEventW(nullptr, TRUE, FALSE, nullptr)) {
        params_.ActivationType = AUDIOCLIENT_ACTIVATION_TYPE_PROCESS_LOOPBACK;
        params_.ProcessLoopbackParams.TargetProcessId = target_pid;
        params_.ProcessLoopbackParams.ProcessLoopbackMode = PROCESS_LOOPBACK_MODE_INCLUDE_TARGET_PROCESS_TREE;
        activate_prop_.vt = VT_BLOB;
        activate_prop_.blob.cbSize = sizeof(params_);
        activate_prop_.blob.pBlobData = reinterpret_cast<BYTE*>(&params_);
    }
    ~ProcessLoopbackActivationHandler() {
        if (audio_client_ != nullptr) {
            audio_client_->Release();
        }
        if (ready_event_ != nullptr) {
            CloseHandle(ready_event_);
        }
    }

    PROPVARIANT* ActivateProp() noexcept { return &activate_prop_; }

    HRESULT STDMETHODCALLTYPE QueryInterface(REFIID riid, void** ppv) override {
        if (ppv == nullptr) {
            return E_POINTER;
        }
        if (riid == __uuidof(IUnknown) || riid == __uuidof(IActivateAudioInterfaceCompletionHandler)) {
            *ppv = static_cast<IActivateAudioInterfaceCompletionHandler*>(this);
            AddRef();
            return S_OK;
        }
        if (riid == __uuidof(IAgileObject)) {
            *ppv = static_cast<IAgileObject*>(this);
            AddRef();
            return S_OK;
        }
        *ppv = nullptr;
        return E_NOINTERFACE;
    }

    ULONG STDMETHODCALLTYPE AddRef() override {
        return static_cast<ULONG>(InterlockedIncrement(&ref_count_));
    }

    ULONG STDMETHODCALLTYPE Release() override {
        const ULONG count = static_cast<ULONG>(InterlockedDecrement(&ref_count_));
        if (count == 0) {
            delete this;
        }
        return count;
    }

    HRESULT STDMETHODCALLTYPE ActivateCompleted(IActivateAudioInterfaceAsyncOperation* operation) override {
        HRESULT hr_activate = E_FAIL;
        IUnknown* punk = nullptr;
        if (operation != nullptr && SUCCEEDED(operation->GetActivateResult(&hr_activate, &punk)) &&
            SUCCEEDED(hr_activate) && punk != nullptr) {
            punk->QueryInterface(__uuidof(IAudioClient), reinterpret_cast<void**>(&audio_client_));
        }
        if (punk != nullptr) {
            punk->Release();
        }
        activate_hr_ = hr_activate;
        SetEvent(ready_event_);
        return S_OK;
    }

    HANDLE ReadyEvent() const noexcept { return ready_event_; }
    HRESULT ActivateHr() const noexcept { return activate_hr_; }
    IAudioClient* TakeAudioClient() noexcept {
        IAudioClient* ptr = audio_client_;
        audio_client_ = nullptr;
        return ptr;
    }

private:
    LONG ref_count_{1};
    HANDLE ready_event_{nullptr};
    HRESULT activate_hr_{E_FAIL};
    IAudioClient* audio_client_{nullptr};
    AUDIOCLIENT_ACTIVATION_PARAMS params_{};
    PROPVARIANT activate_prop_{};
};

}  // namespace

bool RunWindowsProcessLoopback(
    uint32_t target_pid,
    std::atomic<bool>& stop_flag,
    std::atomic<bool>& started_ok,
    RealtimeEngine* engine
) noexcept {
    if (engine == nullptr || target_pid == 0) {
        return false;
    }
    const HRESULT co_hr = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    const bool must_uninit = SUCCEEDED(co_hr);

    auto* handler = new ProcessLoopbackActivationHandler(target_pid);
    IActivateAudioInterfaceAsyncOperation* async_op = nullptr;
    HRESULT hr = ActivateAudioInterfaceAsync(
        VIRTUAL_AUDIO_DEVICE_PROCESS_LOOPBACK,
        __uuidof(IAudioClient),
        handler->ActivateProp(),
        handler,
        &async_op
    );
    if (async_op != nullptr) {
        async_op->Release();
    }
    if (FAILED(hr) || WaitForSingleObject(handler->ReadyEvent(), 1200) != WAIT_OBJECT_0 ||
        FAILED(handler->ActivateHr())) {
        handler->Release();
        if (must_uninit) {
            CoUninitialize();
        }
        return false;
    }

    IAudioClient* client = handler->TakeAudioClient();
    handler->Release();
    if (client == nullptr) {
        if (must_uninit) {
            CoUninitialize();
        }
        return false;
    }

    // Request exact 48,000 Hz mono IEEE float32 [-1, 1] with AUTOCONVERTPCM so Windows performs zero-drift conversion.
    WAVEFORMATEX fmt{};
    fmt.wFormatTag = WAVE_FORMAT_IEEE_FLOAT;
    fmt.nChannels = 1;
    fmt.nSamplesPerSec = kSampleRateHz;
    fmt.wBitsPerSample = 32;
    fmt.nBlockAlign = 4;
    fmt.nAvgBytesPerSec = kSampleRateHz * 4;
    fmt.cbSize = 0;

    const DWORD stream_flags = AUDCLNT_STREAMFLAGS_LOOPBACK |
                               AUDCLNT_STREAMFLAGS_EVENTCALLBACK |
                               AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM |
                               AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY;
    // 20 ms buffer duration (100-ns units).
    hr = client->Initialize(AUDCLNT_SHAREMODE_SHARED, stream_flags, 200000, 0, &fmt, nullptr);
    if (FAILED(hr)) {
        client->Release();
        if (must_uninit) {
            CoUninitialize();
        }
        return false;
    }

    HANDLE sample_event = CreateEventW(nullptr, FALSE, FALSE, nullptr);
    if (sample_event == nullptr || FAILED(client->SetEventHandle(sample_event))) {
        if (sample_event != nullptr) {
            CloseHandle(sample_event);
        }
        client->Release();
        if (must_uninit) {
            CoUninitialize();
        }
        return false;
    }

    IAudioCaptureClient* capture = nullptr;
    hr = client->GetService(__uuidof(IAudioCaptureClient), reinterpret_cast<void**>(&capture));
    if (FAILED(hr) || capture == nullptr || FAILED(client->Start())) {
        if (capture != nullptr) {
            capture->Release();
        }
        CloseHandle(sample_event);
        client->Release();
        if (must_uninit) {
            CoUninitialize();
        }
        return false;
    }

    started_ok.store(true);
    std::vector<float> zeros(kHopSamples, 0.0f);

    while (!stop_flag.load()) {
        const DWORD wait_res = WaitForSingleObject(sample_event, 25);
        if (wait_res != WAIT_OBJECT_0 && wait_res != WAIT_TIMEOUT) {
            break;
        }
        UINT32 packet_frames = 0;
        while (SUCCEEDED(capture->GetNextPacketSize(&packet_frames)) && packet_frames > 0) {
            BYTE* data = nullptr;
            UINT32 num_frames = 0;
            DWORD flags = 0;
            if (FAILED(capture->GetBuffer(&data, &num_frames, &flags, nullptr, nullptr))) {
                break;
            }
            if ((flags & AUDCLNT_BUFFERFLAGS_DATA_DISCONTINUITY) != 0) {
                engine->OnStreamDiscontinuity();
            }
            if ((flags & AUDCLNT_BUFFERFLAGS_SILENT) != 0 || data == nullptr) {
                if (zeros.size() < num_frames) {
                    zeros.assign(num_frames, 0.0f);
                }
                engine->PushPcm(zeros.data(), static_cast<int32_t>(num_frames));
            } else {
                engine->PushPcm(reinterpret_cast<const float*>(data), static_cast<int32_t>(num_frames));
            }
            capture->ReleaseBuffer(num_frames);
        }
    }

    client->Stop();
    capture->Release();
    CloseHandle(sample_event);
    client->Release();
    if (must_uninit) {
        CoUninitialize();
    }
    return true;
}

}  // namespace sp::cue

#else

namespace sp::cue {

bool RunWindowsProcessLoopback(
    uint32_t /*target_pid*/,
    std::atomic<bool>& /*stop_flag*/,
    std::atomic<bool>& started_ok,
    RealtimeEngine* /*engine*/
) noexcept {
    started_ok.store(false);
    return false;
}

}  // namespace sp::cue

#endif
