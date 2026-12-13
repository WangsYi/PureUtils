#ifndef PUREOCR_ENGINE_H
#define PUREOCR_ENGINE_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#if defined(_WIN32)
  #ifdef POCR_BUILDING_DLL
    #define POCR_API __declspec(dllexport)
  #else
    #define POCR_API __declspec(dllimport)
  #endif
#else
  #define POCR_API
#endif

#define POCR_API_VERSION 0x00010000U

#define POCR_CAP_PPOCRV5 (1U << 0)
#define POCR_CAP_CPU     (1U << 1)

POCR_API uint32_t    pocr_api_version(void);
POCR_API uint32_t    pocr_capabilities(void);
POCR_API const char* pocr_last_error(void);

POCR_API int32_t pocr_engine_create_from_memory(
    const uint8_t* det_ptr, uintptr_t det_len,
    const uint8_t* rec_ptr, uintptr_t rec_len,
    const uint8_t* keys_ptr, uintptr_t keys_len,
    int32_t threads,
    uintptr_t* out_engine);

POCR_API void pocr_engine_destroy(uintptr_t engine);

POCR_API int32_t pocr_recognize_rgba(
    uintptr_t engine,
    const uint8_t* rgba_ptr,
    int32_t width,
    int32_t height,
    int32_t stride,
    char** out_json_utf8);

POCR_API void pocr_free_string(char* ptr);

#ifdef __cplusplus
}
#endif

#endif /* PUREOCR_ENGINE_H */
