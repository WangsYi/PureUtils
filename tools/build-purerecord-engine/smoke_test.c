#include "purerecord_engine.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <windows.h>

typedef uint32_t (*fn_api_version)(void);
typedef uint32_t (*fn_capabilities)(void);
typedef const char* (*fn_last_error)(void);
typedef int32_t (*fn_probe_media)(const char*, pre_media_info_t*);
typedef int32_t (*fn_transcode_mp4)(const char*, const char*, const pre_mp4_opts_t*);
typedef int32_t (*fn_transcode_gif)(const char*, const char*, const pre_gif_opts_t*);
typedef int32_t (*fn_encode_test_clip)(const char*, int32_t, int32_t, int32_t, int32_t);

int main(void) {
    HMODULE dll = LoadLibraryA("purerecord_engine.dll");
    if (!dll) {
        fprintf(stderr, "FAIL: LoadLibraryA(purerecord_engine.dll) err=%lu\n", GetLastError());
        return 1;
    }

    fn_api_version p_ver = (fn_api_version)(void*)GetProcAddress(dll, "pre_api_version");
    fn_capabilities p_caps = (fn_capabilities)(void*)GetProcAddress(dll, "pre_capabilities");
    fn_last_error p_err = (fn_last_error)(void*)GetProcAddress(dll, "pre_last_error");
    fn_probe_media p_probe = (fn_probe_media)(void*)GetProcAddress(dll, "pre_probe_media");
    fn_transcode_mp4 p_mp4 = (fn_transcode_mp4)(void*)GetProcAddress(dll, "pre_transcode_mp4");
    fn_transcode_gif p_gif = (fn_transcode_gif)(void*)GetProcAddress(dll, "pre_transcode_gif");
    fn_encode_test_clip p_clip = (fn_encode_test_clip)(void*)GetProcAddress(dll, "pre_encode_test_clip");

    if (!p_ver || !p_caps || !p_err || !p_probe || !p_mp4 || !p_gif || !p_clip) {
        fprintf(stderr, "FAIL: missing one or more pre_* exports\n");
        FreeLibrary(dll);
        return 2;
    }

    uint32_t ver = p_ver();
    uint32_t caps = p_caps();
    printf("purerecord_engine.dll API=0x%08X caps=0x%08X\n", ver, caps);
    if (ver != PRE_API_VERSION) {
        fprintf(stderr, "FAIL: unexpected API version 0x%08X\n", ver);
        FreeLibrary(dll);
        return 3;
    }
    if ((caps & (PRE_CAP_GDI | PRE_CAP_LIBX264 | PRE_CAP_GIF_PALETTE)) !=
        (PRE_CAP_GDI | PRE_CAP_LIBX264 | PRE_CAP_GIF_PALETTE)) {
        fprintf(stderr, "FAIL: missing required capability bits\n");
        FreeLibrary(dll);
        return 4;
    }

    if (p_clip("smoke_raw.mp4", 640, 360, 30, 60) != 0) {
        fprintf(stderr, "FAIL: pre_encode_test_clip: %s\n", p_err());
        FreeLibrary(dll);
        return 5;
    }

    pre_media_info_t info;
    memset(&info, 0, sizeof(info));
    info.size = sizeof(info);
    if (p_probe("smoke_raw.mp4", &info) != 0) {
        fprintf(stderr, "FAIL: pre_probe_media(smoke_raw.mp4): %s\n", p_err());
        FreeLibrary(dll);
        return 6;
    }
    printf("Raw MP4: %dx%d fps=%.2f dur=%.2fs size=%lld codec=%s/%s a=%s fast=%d\n",
           info.width, info.height, info.fps, info.duration_sec,
           (long long)info.size_bytes, info.video_codec, info.pix_fmt,
           info.audio_codec, info.fast_start);
    if (info.width != 640 || info.height != 360 || strcmp(info.video_codec, "h264") != 0 ||
        strcmp(info.pix_fmt, "yuv420p") != 0 || !info.fast_start) {
        fprintf(stderr, "FAIL: unexpected raw MP4 attributes\n");
        FreeLibrary(dll);
        return 7;
    }

    pre_mp4_opts_t mp4_opts;
    memset(&mp4_opts, 0, sizeof(mp4_opts));
    mp4_opts.size = sizeof(mp4_opts);
    mp4_opts.width = 480;
    mp4_opts.height = 270;
    mp4_opts.fps = 24;
    mp4_opts.video_kbps = 450;
    mp4_opts.audio_kbps = 96;
    mp4_opts.prefer_hardware_enc = 0;
    if (p_mp4("smoke_raw.mp4", "smoke_wechat.mp4", &mp4_opts) != 0) {
        fprintf(stderr, "FAIL: pre_transcode_mp4: %s\n", p_err());
        FreeLibrary(dll);
        return 8;
    }

    memset(&info, 0, sizeof(info));
    info.size = sizeof(info);
    if (p_probe("smoke_wechat.mp4", &info) != 0) {
        fprintf(stderr, "FAIL: pre_probe_media(smoke_wechat.mp4): %s\n", p_err());
        FreeLibrary(dll);
        return 9;
    }
    printf("WeChat MP4: %dx%d size=%lld codec=%s/%s fast=%d\n",
           info.width, info.height, (long long)info.size_bytes, info.video_codec, info.pix_fmt, info.fast_start);
    if (info.width != 480 || info.height != 270 || info.size_bytes <= 0 || !info.fast_start) {
        fprintf(stderr, "FAIL: unexpected WeChat MP4 probe\n");
        FreeLibrary(dll);
        return 10;
    }

    pre_gif_opts_t gif_opts;
    memset(&gif_opts, 0, sizeof(gif_opts));
    gif_opts.size = sizeof(gif_opts);
    gif_opts.max_side = 320;
    gif_opts.fps = 12;
    gif_opts.max_colors = 128;
    if (p_gif("smoke_raw.mp4", "smoke_wechat.gif", &gif_opts) != 0) {
        fprintf(stderr, "FAIL: pre_transcode_gif: %s\n", p_err());
        FreeLibrary(dll);
        return 11;
    }

    FILE* gf = fopen("smoke_wechat.gif", "rb");
    if (!gf) {
        fprintf(stderr, "FAIL: open smoke_wechat.gif\n");
        FreeLibrary(dll);
        return 12;
    }
    char hdr[6] = {0};
    fread(hdr, 1, 6, gf);
    fseek(gf, 0, SEEK_END);
    long gif_sz = ftell(gf);
    fclose(gf);
    printf("WeChat GIF: size=%ld header=%.6s\n", gif_sz, hdr);
    if (memcmp(hdr, "GIF89a", 6) != 0 || gif_sz <= 0 || gif_sz > 980 * 1024) {
        fprintf(stderr, "FAIL: invalid GIF output size/header\n");
        FreeLibrary(dll);
        return 13;
    }

    FreeLibrary(dll);
    printf("ALL purerecord_engine.dll smoke checks PASSED!\n");
    return 0;
}
