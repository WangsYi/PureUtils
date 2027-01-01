#include "pureimage_codecs.h"

#include <windows.h>

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef uint32_t (*fn_u32_void)(void);
typedef int32_t (*fn_decode_image)(uint32_t, const uint8_t*, size_t, int32_t, pic_result**);
typedef int32_t (*fn_decode_anim)(uint32_t, const uint8_t*, size_t, pic_result**);
typedef int32_t (PIC_CALL *fn_decode_jpeg_region)(
    const uint8_t*, size_t, int32_t, int32_t, int32_t, int32_t,
    uint8_t*, size_t, size_t, char*, size_t);
typedef int32_t (*fn_res_i32)(const pic_result*);
typedef uint32_t (*fn_res_u32)(const pic_result*);
typedef int32_t (*fn_res_idx_i32)(const pic_result*, int32_t);
typedef const uint8_t* (*fn_res_frame_rgba)(const pic_result*, int32_t, size_t*);
typedef const uint8_t* (*fn_res_exif)(const pic_result*, size_t*);
typedef const char* (*fn_res_err)(const pic_result*);
typedef void (*fn_res_free)(pic_result*);

/* Synthetic 64x48 4:2:0 JPEG (Q95): TL red, TR green, BL blue, BR yellow. */
static const uint8_t k_synthetic_jpeg[778] = {
    0xFF, 0xD8, 0xFF, 0xDB, 0x00, 0x84, 0x00, 0x02, 0x01, 0x01, 0x01, 0x01, 0x01, 0x02, 0x01, 0x01,
    0x01, 0x02, 0x02, 0x02, 0x02, 0x02, 0x04, 0x03, 0x02, 0x02, 0x02, 0x02, 0x05, 0x04, 0x04, 0x03,
    0x04, 0x06, 0x05, 0x06, 0x06, 0x06, 0x05, 0x06, 0x06, 0x06, 0x07, 0x09, 0x08, 0x06, 0x07, 0x09,
    0x07, 0x06, 0x06, 0x08, 0x0B, 0x08, 0x09, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x06, 0x08, 0x0B, 0x0C,
    0x0B, 0x0A, 0x0C, 0x09, 0x0A, 0x0A, 0x0A, 0x01, 0x02, 0x02, 0x02, 0x02, 0x02, 0x02, 0x05, 0x03,
    0x03, 0x05, 0x0A, 0x07, 0x06, 0x07, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A,
    0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A,
    0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A,
    0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0x0A, 0xFF, 0xC0, 0x00, 0x11, 0x08, 0x00, 0x30, 0x00,
    0x40, 0x03, 0x01, 0x22, 0x00, 0x02, 0x11, 0x01, 0x03, 0x11, 0x01, 0xFF, 0xC4, 0x01, 0xA2, 0x00,
    0x00, 0x01, 0x05, 0x01, 0x01, 0x01, 0x01, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0A, 0x0B, 0x10, 0x00, 0x02, 0x01,
    0x03, 0x03, 0x02, 0x04, 0x03, 0x05, 0x05, 0x04, 0x04, 0x00, 0x00, 0x01, 0x7D, 0x01, 0x02, 0x03,
    0x00, 0x04, 0x11, 0x05, 0x12, 0x21, 0x31, 0x41, 0x06, 0x13, 0x51, 0x61, 0x07, 0x22, 0x71, 0x14,
    0x32, 0x81, 0x91, 0xA1, 0x08, 0x23, 0x42, 0xB1, 0xC1, 0x15, 0x52, 0xD1, 0xF0, 0x24, 0x33, 0x62,
    0x72, 0x82, 0x09, 0x0A, 0x16, 0x17, 0x18, 0x19, 0x1A, 0x25, 0x26, 0x27, 0x28, 0x29, 0x2A, 0x34,
    0x35, 0x36, 0x37, 0x38, 0x39, 0x3A, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48, 0x49, 0x4A, 0x53, 0x54,
    0x55, 0x56, 0x57, 0x58, 0x59, 0x5A, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68, 0x69, 0x6A, 0x73, 0x74,
    0x75, 0x76, 0x77, 0x78, 0x79, 0x7A, 0x83, 0x84, 0x85, 0x86, 0x87, 0x88, 0x89, 0x8A, 0x92, 0x93,
    0x94, 0x95, 0x96, 0x97, 0x98, 0x99, 0x9A, 0xA2, 0xA3, 0xA4, 0xA5, 0xA6, 0xA7, 0xA8, 0xA9, 0xAA,
    0xB2, 0xB3, 0xB4, 0xB5, 0xB6, 0xB7, 0xB8, 0xB9, 0xBA, 0xC2, 0xC3, 0xC4, 0xC5, 0xC6, 0xC7, 0xC8,
    0xC9, 0xCA, 0xD2, 0xD3, 0xD4, 0xD5, 0xD6, 0xD7, 0xD8, 0xD9, 0xDA, 0xE1, 0xE2, 0xE3, 0xE4, 0xE5,
    0xE6, 0xE7, 0xE8, 0xE9, 0xEA, 0xF1, 0xF2, 0xF3, 0xF4, 0xF5, 0xF6, 0xF7, 0xF8, 0xF9, 0xFA, 0x01,
    0x00, 0x03, 0x01, 0x01, 0x01, 0x01, 0x01, 0x01, 0x01, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00,
    0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0A, 0x0B, 0x11, 0x00, 0x02, 0x01,
    0x02, 0x04, 0x04, 0x03, 0x04, 0x07, 0x05, 0x04, 0x04, 0x00, 0x01, 0x02, 0x77, 0x00, 0x01, 0x02,
    0x03, 0x11, 0x04, 0x05, 0x21, 0x31, 0x06, 0x12, 0x41, 0x51, 0x07, 0x61, 0x71, 0x13, 0x22, 0x32,
    0x81, 0x08, 0x14, 0x42, 0x91, 0xA1, 0xB1, 0xC1, 0x09, 0x23, 0x33, 0x52, 0xF0, 0x15, 0x62, 0x72,
    0xD1, 0x0A, 0x16, 0x24, 0x34, 0xE1, 0x25, 0xF1, 0x17, 0x18, 0x19, 0x1A, 0x26, 0x27, 0x28, 0x29,
    0x2A, 0x35, 0x36, 0x37, 0x38, 0x39, 0x3A, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48, 0x49, 0x4A, 0x53,
    0x54, 0x55, 0x56, 0x57, 0x58, 0x59, 0x5A, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68, 0x69, 0x6A, 0x73,
    0x74, 0x75, 0x76, 0x77, 0x78, 0x79, 0x7A, 0x82, 0x83, 0x84, 0x85, 0x86, 0x87, 0x88, 0x89, 0x8A,
    0x92, 0x93, 0x94, 0x95, 0x96, 0x97, 0x98, 0x99, 0x9A, 0xA2, 0xA3, 0xA4, 0xA5, 0xA6, 0xA7, 0xA8,
    0xA9, 0xAA, 0xB2, 0xB3, 0xB4, 0xB5, 0xB6, 0xB7, 0xB8, 0xB9, 0xBA, 0xC2, 0xC3, 0xC4, 0xC5, 0xC6,
    0xC7, 0xC8, 0xC9, 0xCA, 0xD2, 0xD3, 0xD4, 0xD5, 0xD6, 0xD7, 0xD8, 0xD9, 0xDA, 0xE2, 0xE3, 0xE4,
    0xE5, 0xE6, 0xE7, 0xE8, 0xE9, 0xEA, 0xF2, 0xF3, 0xF4, 0xF5, 0xF6, 0xF7, 0xF8, 0xF9, 0xFA, 0xFF,
    0xDA, 0x00, 0x0C, 0x03, 0x01, 0x00, 0x02, 0x11, 0x03, 0x11, 0x00, 0x3F, 0x00, 0xF9, 0xDE, 0x8A,
    0x28, 0xAF, 0xC1, 0xCF, 0xF5, 0xA0, 0x28, 0xA2, 0x8A, 0x00, 0xFA, 0x92, 0x8A, 0x28, 0xAF, 0xCD,
    0xCF, 0xF9, 0x87, 0x0A, 0x28, 0xA2, 0x80, 0x3E, 0x5B, 0xA2, 0xB8, 0x3A, 0x2B, 0xFD, 0x2E, 0xFF,
    0x00, 0x89, 0x2F, 0xFF, 0x00, 0xA9, 0xEF, 0xFE, 0x5A, 0xFF, 0x00, 0xF7, 0xC1, 0xFE, 0xC6, 0x7F,
    0xC4, 0xEB, 0x7F, 0xD4, 0x87, 0xFF, 0x00, 0x2E, 0xBF, 0xFB, 0xD8, 0xEF, 0x28, 0xAE, 0x0E, 0x8A,
    0x3F, 0xE2, 0x4B, 0xFF, 0x00, 0xEA, 0x7B, 0xFF, 0x00, 0x96, 0xBF, 0xFD, 0xF0, 0x1F, 0xF1, 0x3A,
    0xDF, 0xF5, 0x21, 0xFF, 0x00, 0xCB, 0xAF, 0xFE, 0xF6, 0x3E, 0xE0, 0xA2, 0xBE, 0xF8, 0xA2, 0xBF,
    0xC8, 0x1F, 0xF8, 0x89, 0x3F, 0xF5, 0x0B, 0xFF, 0x00, 0x93, 0xFF, 0x00, 0xF6, 0x87, 0xF1, 0x5F,
    0xFC, 0x4A, 0xC7, 0xFD, 0x4D, 0xFF, 0x00, 0xF2, 0xDF, 0xFF, 0x00, 0xBB, 0x9F, 0x03, 0xD1, 0x5F,
    0x7C, 0x51, 0x47, 0xFC, 0x44, 0x9F, 0xFA, 0x85, 0xFF, 0x00, 0xC9, 0xFF, 0x00, 0xFB, 0x40, 0xFF,
    0x00, 0x89, 0x58, 0xFF, 0x00, 0xA9, 0xBF, 0xFE, 0x5B, 0xFF, 0x00, 0xF7, 0x73, 0xF0, 0x9E, 0x8A,
    0x28, 0xAF, 0xFA, 0x64, 0x3C, 0x70, 0xA2, 0x8A, 0x28, 0x03, 0xF7, 0x62, 0x8A, 0x28, 0xAF, 0xF9,
    0x4B, 0x3F, 0xB4, 0x02, 0x8A, 0x28, 0xA0, 0x0F, 0xFF, 0xD9
};

static int verify_jpeg_region_case(
    fn_decode_jpeg_region p_decode_jpeg_region,
    const uint8_t* full_rgba,
    int32_t full_w,
    int32_t rx,
    int32_t ry,
    int32_t rw,
    int32_t rh,
    size_t pad_bytes) {
    size_t row_bytes = (size_t)rw * 4;
    size_t stride = row_bytes + pad_bytes;
    size_t total = (size_t)rh * stride;
    uint8_t* buf = (uint8_t*)malloc(total);
    if (!buf) {
        fprintf(stderr, "OOM allocating region buffer\n");
        return 1;
    }
    memset(buf, 0xA5, total);

    char err_buf[256];
    memset(err_buf, 0, sizeof(err_buf));
    int32_t rc = p_decode_jpeg_region(
        k_synthetic_jpeg, sizeof(k_synthetic_jpeg),
        rx, ry, rw, rh,
        buf, stride, total,
        err_buf, sizeof(err_buf));
    if (rc != PIC_OK) {
        fprintf(stderr, "pic_decode_jpeg_region(%d,%d,%dx%d) failed: rc=%d err=%s\n",
            rx, ry, rw, rh, rc, err_buf);
        free(buf);
        return 1;
    }

    int max_diff = 0;
    for (int32_t y = 0; y < rh; y++) {
        const uint8_t* roi_row = buf + (size_t)y * stride;
        const uint8_t* ref_row = full_rgba + ((size_t)(ry + y) * (size_t)full_w + (size_t)rx) * 4;
        for (int32_t x = 0; x < rw; x++) {
            for (int c = 0; c < 4; c++) {
                int diff = (int)roi_row[x * 4 + c] - (int)ref_row[x * 4 + c];
                if (diff < 0) diff = -diff;
                if (diff > max_diff) max_diff = diff;
                if (diff > 2) {
                    fprintf(stderr, "ROI(%d,%d,%dx%d) pixel mismatch at (%d,%d) ch=%d: got=%u want=%u\n",
                        rx, ry, rw, rh, x, y, c, roi_row[x * 4 + c], ref_row[x * 4 + c]);
                    free(buf);
                    return 1;
                }
            }
            if (roi_row[x * 4 + 3] != 255) {
                fprintf(stderr, "ROI(%d,%d,%dx%d) alpha != 255 at (%d,%d): got=%u\n",
                    rx, ry, rw, rh, x, y, roi_row[x * 4 + 3]);
                free(buf);
                return 1;
            }
        }
        for (size_t p = 0; p < pad_bytes; p++) {
            if (roi_row[row_bytes + p] != 0xA5) {
                fprintf(stderr, "ROI(%d,%d,%dx%d) overwrote stride padding at row %d byte %llu\n",
                    rx, ry, rw, rh, y, (unsigned long long)p);
                free(buf);
                return 1;
            }
        }
    }

    printf("PASS JPEG ROI (%d,%d,%dx%d pad=%llu) max_diff=%d\n",
        rx, ry, rw, rh, (unsigned long long)pad_bytes, max_diff);
    free(buf);
    return 0;
}

static uint8_t* read_entire_file(const char* path, size_t* out_len) {
    FILE* f = fopen(path, "rb");
    if (!f) return NULL;
    if (fseek(f, 0, SEEK_END) != 0) {
        fclose(f);
        return NULL;
    }
    long sz = ftell(f);
    if (sz <= 0 || fseek(f, 0, SEEK_SET) != 0) {
        fclose(f);
        return NULL;
    }
    uint8_t* buf = (uint8_t*)malloc((size_t)sz);
    if (!buf) {
        fclose(f);
        return NULL;
    }
    size_t n = fread(buf, 1, (size_t)sz, f);
    fclose(f);
    if (n != (size_t)sz) {
        free(buf);
        return NULL;
    }
    *out_len = n;
    return buf;
}

static uint32_t format_from_path(const char* path) {
    const char* dot = strrchr(path, '.');
    if (!dot) return PIC_FMT_AUTO;
    if (_stricmp(dot, ".jpg") == 0 || _stricmp(dot, ".jpeg") == 0) return PIC_FMT_JPEG;
    if (_stricmp(dot, ".webp") == 0) return PIC_FMT_WEBP;
    if (_stricmp(dot, ".avif") == 0) return PIC_FMT_AVIF;
    if (_stricmp(dot, ".heic") == 0 || _stricmp(dot, ".heif") == 0) return PIC_FMT_HEIC;
    if (_stricmp(dot, ".jxl") == 0) return PIC_FMT_JXL;
    return PIC_FMT_AUTO;
}

int main(int argc, char** argv) {
    HMODULE dll = LoadLibraryA("pureimage_codecs.dll");
    if (!dll) {
        fprintf(stderr, "LoadLibraryA(pureimage_codecs.dll) failed: %lu\n", GetLastError());
        return 1;
    }

#define LOAD_SYM(var, typ, name) \
    typ var = (typ)(void*)GetProcAddress(dll, name); \
    if (!var) { fprintf(stderr, "Missing export %s\n", name); return 1; }

    LOAD_SYM(p_api_version, fn_u32_void, "pic_api_version")
    LOAD_SYM(p_capabilities, fn_u32_void, "pic_capabilities")
    LOAD_SYM(p_decode_image, fn_decode_image, "pic_decode_image")
    LOAD_SYM(p_decode_anim, fn_decode_anim, "pic_decode_animation")
    LOAD_SYM(p_decode_jpeg_region, fn_decode_jpeg_region, "pic_decode_jpeg_region")
    LOAD_SYM(p_frame_count, fn_res_i32, "pic_result_frame_count")
    LOAD_SYM(p_orig_w, fn_res_i32, "pic_result_orig_width")
    LOAD_SYM(p_orig_h, fn_res_i32, "pic_result_orig_height")
    LOAD_SYM(p_flags, fn_res_u32, "pic_result_flags")
    LOAD_SYM(p_frame_w, fn_res_idx_i32, "pic_result_frame_width")
    LOAD_SYM(p_frame_h, fn_res_idx_i32, "pic_result_frame_height")
    LOAD_SYM(p_frame_delay, fn_res_idx_i32, "pic_result_frame_delay_ms")
    LOAD_SYM(p_frame_rgba, fn_res_frame_rgba, "pic_result_frame_rgba")
    LOAD_SYM(p_exif, fn_res_exif, "pic_result_exif")
    LOAD_SYM(p_error, fn_res_err, "pic_result_error")
    LOAD_SYM(p_free, fn_res_free, "pic_result_free")

    uint32_t ver = p_api_version();
    uint32_t caps = p_capabilities();
    uint32_t want_caps = PIC_CAP_JPEG | PIC_CAP_WEBP | PIC_CAP_AVIF | PIC_CAP_HEIC | PIC_CAP_JXL | PIC_CAP_JPEG_REGION;
    printf("pureimage_codecs.dll API=0x%08X caps=0x%02X\n", ver, caps);
    if (ver != PIC_API_VERSION || (caps & want_caps) != want_caps) {
        fprintf(stderr, "Unexpected API/caps\n");
        return 1;
    }

    /* Corrupt input must return non-zero error without crashing */
    {
        const uint8_t garbage[8] = {0, 1, 2, 3, 4, 5, 6, 7};
        pic_result* res = NULL;
        int32_t rc = p_decode_image(PIC_FMT_AUTO, garbage, sizeof(garbage), 0, &res);
        if (rc == PIC_OK) {
            fprintf(stderr, "Expected error decoding garbage buffer\n");
            if (res) p_free(res);
            return 1;
        }
        printf("Corrupt probe ok: rc=%d msg=\"%s\"\n", rc, p_error(res));
        if (res) p_free(res);

        uint8_t dummy[16 * 16 * 4];
        char err_buf[256];
        memset(err_buf, 0, sizeof(err_buf));
        int32_t rrc = p_decode_jpeg_region(garbage, sizeof(garbage), 0, 0, 16, 16, dummy, 16 * 4, sizeof(dummy), err_buf, sizeof(err_buf));
        if (rrc == PIC_OK || err_buf[0] == '\0') {
            fprintf(stderr, "Expected error from pic_decode_jpeg_region on garbage input: rc=%d err=%s\n", rrc, err_buf);
            return 1;
        }
        printf("Corrupt JPEG ROI probe ok: rc=%d msg=\"%s\"\n", rrc, err_buf);
    }

    /* Synthetic JPEG sub-rectangle pixel accuracy & bounds validation */
    {
        pic_result* full_res = NULL;
        int32_t frc = p_decode_image(PIC_FMT_JPEG, k_synthetic_jpeg, sizeof(k_synthetic_jpeg), 0, &full_res);
        if (frc != PIC_OK || !full_res) {
            fprintf(stderr, "Full decode of synthetic JPEG failed: rc=%d err=%s\n",
                frc, full_res ? p_error(full_res) : "(null)");
            if (full_res) p_free(full_res);
            return 1;
        }
        int32_t ow = p_frame_w(full_res, 0);
        int32_t oh = p_frame_h(full_res, 0);
        size_t full_len = 0;
        const uint8_t* full_rgba = p_frame_rgba(full_res, 0, &full_len);
        if (ow != 64 || oh != 48 || !full_rgba || full_len != (size_t)ow * (size_t)oh * 4) {
            fprintf(stderr, "Unexpected synthetic JPEG full decode %dx%d len=%llu\n",
                ow, oh, (unsigned long long)full_len);
            p_free(full_res);
            return 1;
        }

        /* Out-of-bounds and undersized buffer checks */
        uint8_t small_buf[64];
        char err_buf[256];
        if (p_decode_jpeg_region(k_synthetic_jpeg, sizeof(k_synthetic_jpeg), 40, 0, 32, 16, small_buf, 32 * 4, 32 * 16 * 4, err_buf, sizeof(err_buf)) != PIC_ERR_INVALID_ARG) {
            fprintf(stderr, "Expected PIC_ERR_INVALID_ARG for out-of-bounds JPEG ROI\n");
            p_free(full_res);
            return 1;
        }
        if (p_decode_jpeg_region(k_synthetic_jpeg, sizeof(k_synthetic_jpeg), 0, 0, 16, 16, small_buf, 16 * 4, sizeof(small_buf), err_buf, sizeof(err_buf)) != PIC_ERR_INVALID_ARG) {
            fprintf(stderr, "Expected PIC_ERR_INVALID_ARG for undersized JPEG ROI buffer\n");
            p_free(full_res);
            return 1;
        }

        /* MCU-aligned zero-copy path spanning all 4 color quadrants */
        if (verify_jpeg_region_case(p_decode_jpeg_region, full_rgba, ow, 16, 16, 32, 16, 0) != 0) {
            p_free(full_res);
            return 1;
        }
        /* Non-MCU-aligned crop + vertical skip + padded stride canary check */
        if (verify_jpeg_region_case(p_decode_jpeg_region, full_rgba, ow, 5, 7, 37, 23, 16) != 0) {
            p_free(full_res);
            return 1;
        }
        p_free(full_res);
    }

    for (int i = 1; i < argc; i++) {
        const char* path = argv[i];
        size_t len = 0;
        uint8_t* raw = read_entire_file(path, &len);
        if (!raw) {
            fprintf(stderr, "Failed reading %s\n", path);
            return 1;
        }

        uint32_t fmt = format_from_path(path);
        int expect_anim = (strstr(path, "_anim.") != NULL);
        pic_result* res = NULL;
        int32_t rc = expect_anim
            ? p_decode_anim(fmt, raw, len, &res)
            : p_decode_image(fmt, raw, len, fmt == PIC_FMT_JPEG ? 1600 : 0, &res);

        if (rc != PIC_OK || !res) {
            fprintf(stderr, "Decode failed for %s: rc=%d err=%s\n", path, rc, res ? p_error(res) : "(null)");
            if (res) p_free(res);
            free(raw);
            return 1;
        }

        int32_t fc = p_frame_count(res);
        int32_t ow = p_orig_w(res);
        int32_t oh = p_orig_h(res);
        int32_t fw = p_frame_w(res, 0);
        int32_t fh = p_frame_h(res, 0);
        size_t rgba_len = 0;
        const uint8_t* rgba = p_frame_rgba(res, 0, &rgba_len);
        size_t exif_len = 0;
        (void)p_exif(res, &exif_len);

        if (fc < 1 || fw <= 0 || fh <= 0 || !rgba || rgba_len != (size_t)fw * (size_t)fh * 4) {
            fprintf(stderr, "Invalid decoded output for %s: fc=%d %dx%d rgba=%p len=%llu\n",
                path, fc, fw, fh, (const void*)rgba, (unsigned long long)rgba_len);
            p_free(res);
            free(raw);
            return 1;
        }
        if (expect_anim) {
            int32_t d0 = p_frame_delay(res, 0);
            if (fc < 2 || d0 <= 0) {
                fprintf(stderr, "Expected animated multi-frame decode for %s: fc=%d delay0=%d\n", path, fc, d0);
                p_free(res);
                free(raw);
                return 1;
            }
        }
        if (fmt == PIC_FMT_JPEG && (fw > ow || fh > oh)) {
            fprintf(stderr, "Unexpected JPEG upscale for %s: orig=%dx%d frame0=%dx%d\n", path, ow, oh, fw, fh);
            p_free(res);
            free(raw);
            return 1;
        }
        printf("PASS %s -> frames=%d orig=%dx%d frame0=%dx%d flags=0x%X exif=%llu\n",
            path, fc, ow, oh, fw, fh, p_flags(res), (unsigned long long)exif_len);
        p_free(res);
        free(raw);
    }

    FreeLibrary(dll);
    return 0;
}
