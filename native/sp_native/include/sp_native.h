#pragma once

#include <stdint.h>

#ifdef _WIN32
#ifdef SP_NATIVE_BUILD
#define SP_API __declspec(dllexport)
#else
#define SP_API __declspec(dllimport)
#endif
#else
#define SP_API __attribute__((visibility("default")))
#endif

#ifdef __cplusplus
extern "C" {
#endif

enum {
    SP_COLOR_RED = 0,
    SP_COLOR_YELLOW = 1,
};

enum {
    SP_REASON_NONE = 0,
    SP_REASON_AUDIO = 1,
    SP_REASON_VISUAL = 2,
    SP_REASON_AUDIO_VISUAL = 3,
};

typedef struct sp_cue_handle sp_cue_handle;

typedef struct sp_cue_event {
    int64_t timestamp_ms;
    int32_t color;
    int32_t reason;
} sp_cue_event;

typedef struct sp_minimap_pose {
    float x;
    float y;
    float scale;
    float correlation;
    float exclusivity;
    float psr;
    float chamfer_dist;
    int32_t is_indoor;
    int32_t valid;
} sp_minimap_pose;

SP_API int32_t sp_native_abi_version(void);

SP_API sp_cue_handle* sp_cue_create(const char* bank_path);
SP_API void sp_cue_destroy(sp_cue_handle* handle);
SP_API void sp_cue_reset(sp_cue_handle* handle);

SP_API int32_t sp_cue_push_pcm(sp_cue_handle* handle, const float* mono_samples, int32_t sample_count);
SP_API int32_t sp_cue_hop_scores(sp_cue_handle* handle, const float* hop240, float out_scores[2]);

SP_API int32_t sp_cue_push_rgba(
    sp_cue_handle* handle,
    const uint8_t* rgba,
    int32_t width,
    int32_t height,
    int32_t stride_bytes
);

SP_API void sp_cue_resize_rgba_to_rgb320x180(
    const uint8_t* rgba,
    int32_t width,
    int32_t height,
    int32_t stride_bytes,
    uint8_t* out_rgb320x180
);

SP_API void sp_cue_extract_lines_rgb320x180(
    const uint8_t* rgb320x180,
    int32_t stride_bytes,
    int32_t out_lines12[12]
);

SP_API void sp_cue_classify_levels(const int32_t lines12[12], int32_t out_levels2[2]);

SP_API int32_t sp_cue_fusion_step(
    sp_cue_handle* handle,
    int64_t timestamp_ms,
    int32_t has_audio,
    const float audio_scores2[2],
    int32_t has_visual,
    const int32_t visual_levels2[2],
    sp_cue_event out_events2[2]
);

SP_API int32_t sp_cue_pop_events(sp_cue_handle* handle, sp_cue_event* out_events, int32_t max_events);

SP_API int32_t sp_cue_start_process_audio(sp_cue_handle* handle, uint32_t target_pid);
SP_API void sp_cue_stop_process_audio(sp_cue_handle* handle);
SP_API void sp_cue_begin_recording(sp_cue_handle* handle);
SP_API int64_t sp_cue_recorded_samples(sp_cue_handle* handle);
SP_API int32_t sp_cue_write_wav(sp_cue_handle* handle, const char* wav_path);

SP_API int32_t sp_locate_minimap_lcn(
    const uint8_t* basemap_rgba,
    int32_t base_w,
    int32_t base_h,
    int32_t base_stride,
    const uint8_t* frame_rgba,
    int32_t frame_w,
    int32_t frame_h,
    int32_t frame_stride,
    float mini_cx,
    float mini_cy,
    float mini_radius,
    float base_scale,
    float search_cx,
    float search_cy,
    float search_radius,
    sp_minimap_pose* out_pose
);

SP_API int32_t sp_extract_bezel_compass_phase(
    const uint8_t* frame_rgba,
    int32_t frame_w,
    int32_t frame_h,
    int32_t frame_stride,
    float mini_cx,
    float mini_cy,
    float bezel_radius,
    float* out_phase_deg,
    float* out_psr
);

#ifdef __cplusplus
}
#endif
