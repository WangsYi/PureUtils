#ifndef PURERECORD_ENGINE_H
#define PURERECORD_ENGINE_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#if defined(_WIN32)
  #ifdef PRE_BUILDING_DLL
    #define PRE_API __declspec(dllexport)
  #else
    #define PRE_API __declspec(dllimport)
  #endif
#else
  #define PRE_API
#endif

#define PRE_API_VERSION 0x00010000U

#define PRE_CAP_WGC              (1U << 0)
#define PRE_CAP_DXGI             (1U << 1)
#define PRE_CAP_GDI              (1U << 2)
#define PRE_CAP_WASAPI           (1U << 3)
#define PRE_CAP_PROCESS_LOOPBACK (1U << 4)
#define PRE_CAP_HW_MF            (1U << 5)
#define PRE_CAP_LIBX264          (1U << 6)
#define PRE_CAP_GIF_PALETTE      (1U << 7)

#define PRE_SOURCE_REGION   0U
#define PRE_SOURCE_MONITOR  1U
#define PRE_SOURCE_WINDOW   2U

#define PRE_METHOD_UNKNOWN  0U
#define PRE_METHOD_WGC      1U
#define PRE_METHOD_DXGI     2U
#define PRE_METHOD_GDI      3U

#define PRE_FLAG_LOSSLESS_RAW (1U << 0)

typedef struct pre_record_config_s {
    uint32_t size;
    uint32_t source_mode;
    int32_t  left;
    int32_t  top;
    int32_t  width;
    int32_t  height;
    uint64_t hwnd;
    uint32_t target_pid;
    int32_t  fps;
    int32_t  video_kbps;
    int32_t  audio_kbps;
    int32_t  record_system_audio;
    int32_t  record_mic_audio;
    int32_t  game_process_audio_only;
    int32_t  include_cursor;
    int32_t  prefer_hardware_enc;
    uint32_t reserved_flags;
    const char* output_path_utf8;
} pre_record_config_t;

typedef struct pre_stats_s {
    uint32_t size;
    uint32_t capture_method;
    int64_t  elapsed_ms;
    int64_t  bytes_written;
    int64_t  frames_encoded;
    int64_t  dropped_frames;
    int32_t  paused;
    int32_t  active;
    int32_t  using_hardware;
    int32_t  reserved;
} pre_stats_t;

typedef struct pre_media_info_s {
    uint32_t size;
    int32_t  width;
    int32_t  height;
    int32_t  has_audio;
    int32_t  fast_start;
    int32_t  reserved;
    double   fps;
    double   duration_sec;
    int64_t  size_bytes;
    char     video_codec[32];
    char     pix_fmt[32];
    char     audio_codec[32];
} pre_media_info_t;

typedef struct pre_mp4_opts_s {
    uint32_t size;
    int32_t  width;
    int32_t  height;
    int32_t  fps;
    int32_t  video_kbps;
    int32_t  audio_kbps;
    int32_t  crf;
    int32_t  prefer_hardware_enc;
} pre_mp4_opts_t;

typedef struct pre_gif_opts_s {
    uint32_t size;
    int32_t  max_side;
    int32_t  fps;
    int32_t  max_colors;
} pre_gif_opts_t;

PRE_API uint32_t    pre_api_version(void);
PRE_API uint32_t    pre_capabilities(void);
PRE_API const char* pre_last_error(void);

PRE_API int32_t pre_session_create(const pre_record_config_t* cfg, void** out_handle);
PRE_API int32_t pre_session_start(void* handle);
PRE_API int32_t pre_session_pause(void* handle, int32_t paused);
PRE_API int32_t pre_session_stop(void* handle);
PRE_API int32_t pre_session_stats(void* handle, pre_stats_t* out_stats);
PRE_API void    pre_session_destroy(void* handle);

PRE_API int32_t pre_probe_media(const char* path_utf8, pre_media_info_t* out_info);
PRE_API int32_t pre_transcode_mp4(const char* in_path_utf8, const char* out_path_utf8, const pre_mp4_opts_t* opts);
PRE_API int32_t pre_transcode_gif(const char* in_path_utf8, const char* out_path_utf8, const pre_gif_opts_t* opts);
PRE_API int32_t pre_encode_test_clip(const char* out_path_utf8, int32_t width, int32_t height, int32_t fps, int32_t frame_count);

#ifdef __cplusplus
}
#endif

#endif
