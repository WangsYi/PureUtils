#![allow(clippy::missing_safety_doc)]

use std::cell::RefCell;
use std::ffi::{c_char, CString};
use std::panic::{self, AssertUnwindSafe};
use std::ptr;
use std::slice;
use std::sync::Mutex;

use image::{DynamicImage, RgbImage};
use ocr_rs::{Backend, OcrEngine, OcrEngineConfig, PrecisionMode};
use serde::Serialize;

const POCR_API_VERSION: u32 = 0x0001_0000;
const POCR_CAP_PPOCRV5: u32 = 1 << 0;
const POCR_CAP_CPU: u32 = 1 << 1;

thread_local! {
    static LAST_ERROR: RefCell<Option<CString>> = const { RefCell::new(None) };
}

fn set_last_error(msg: &str) {
    let cleaned = msg.replace('\0', " ");
    let cstr = CString::new(cleaned).unwrap_or_else(|_| CString::new("ocr error").unwrap());
    LAST_ERROR.with(|slot| {
        *slot.borrow_mut() = Some(cstr);
    });
}

fn clear_last_error() {
    LAST_ERROR.with(|slot| {
        *slot.borrow_mut() = None;
    });
}

#[derive(Serialize)]
struct JsonLine {
    text: String,
    x: f32,
    y: f32,
    w: f32,
    h: f32,
    confidence: f32,
}

#[derive(Serialize)]
struct JsonPayload {
    lines: Vec<JsonLine>,
}

#[no_mangle]
pub extern "C" fn pocr_api_version() -> u32 {
    POCR_API_VERSION
}

#[no_mangle]
pub extern "C" fn pocr_capabilities() -> u32 {
    POCR_CAP_PPOCRV5 | POCR_CAP_CPU
}

#[no_mangle]
pub extern "C" fn pocr_last_error() -> *const c_char {
    LAST_ERROR.with(|slot| {
        slot.borrow()
            .as_ref()
            .map_or(ptr::null(), |c| c.as_ptr())
    })
}

#[no_mangle]
pub unsafe extern "C" fn pocr_engine_create_from_memory(
    det_ptr: *const u8,
    det_len: usize,
    rec_ptr: *const u8,
    rec_len: usize,
    keys_ptr: *const u8,
    keys_len: usize,
    threads: i32,
    out_engine: *mut usize,
) -> i32 {
    clear_last_error();
    if out_engine.is_null() {
        set_last_error("out_engine is null");
        return -1;
    }
    *out_engine = 0;

    if det_ptr.is_null()
        || det_len == 0
        || rec_ptr.is_null()
        || rec_len == 0
        || keys_ptr.is_null()
        || keys_len == 0
    {
        set_last_error("model or keys buffer is empty");
        return -1;
    }

    let det = slice::from_raw_parts(det_ptr, det_len);
    let rec = slice::from_raw_parts(rec_ptr, rec_len);
    let keys = slice::from_raw_parts(keys_ptr, keys_len);

    let res = panic::catch_unwind(AssertUnwindSafe(|| {
        let mut cfg = OcrEngineConfig::default();
        cfg.backend = Backend::CPU;
        cfg.thread_count = threads.clamp(1, 8);
        cfg.precision_mode = PrecisionMode::Normal;
        OcrEngine::from_bytes(det, rec, keys, Some(cfg))
    }));

    match res {
        Ok(Ok(engine)) => {
            *out_engine = Box::into_raw(Box::new(Mutex::new(engine))) as usize;
            0
        }
        Ok(Err(err)) => {
            set_last_error(&format!("create engine failed: {err}"));
            -2
        }
        Err(_) => {
            set_last_error("panic while initializing OcrEngine");
            -3
        }
    }
}

#[no_mangle]
pub unsafe extern "C" fn pocr_engine_destroy(engine: usize) {
    if engine != 0 {
        let _ = panic::catch_unwind(AssertUnwindSafe(|| {
            drop(Box::from_raw(engine as *mut Mutex<OcrEngine>));
        }));
    }
}

#[no_mangle]
pub unsafe extern "C" fn pocr_recognize_rgba(
    engine: usize,
    rgba_ptr: *const u8,
    width: i32,
    height: i32,
    stride: i32,
    out_json_utf8: *mut *mut c_char,
) -> i32 {
    clear_last_error();
    if out_json_utf8.is_null() {
        set_last_error("out_json_utf8 is null");
        return -1;
    }
    *out_json_utf8 = ptr::null_mut();

    if engine == 0 || rgba_ptr.is_null() || width <= 0 || height <= 0 || stride < width * 4 {
        set_last_error("invalid image or engine arguments");
        return -1;
    }

    let w = width as usize;
    let h = height as usize;
    let st = stride as usize;
    let total_src = st.saturating_mul(h);
    let src = slice::from_raw_parts(rgba_ptr, total_src);

    let res = panic::catch_unwind(AssertUnwindSafe(|| -> Result<String, String> {
        let mut rgb = Vec::with_capacity(w * h * 3);
        for y in 0..h {
            let row = &src[y * st..y * st + w * 4];
            for px in row.chunks_exact(4) {
                let a = px[3];
                if a == 255 {
                    rgb.push(px[0]);
                    rgb.push(px[1]);
                    rgb.push(px[2]);
                } else {
                    // Composite translucent pixels over white so anti-aliased edges stay sharp.
                    let alpha = a as u16;
                    let inv = 255 - alpha;
                    rgb.push(((px[0] as u16 * alpha + 255 * inv + 127) / 255) as u8);
                    rgb.push(((px[1] as u16 * alpha + 255 * inv + 127) / 255) as u8);
                    rgb.push(((px[2] as u16 * alpha + 255 * inv + 127) / 255) as u8);
                }
            }
        }
        let img = RgbImage::from_raw(width as u32, height as u32, rgb)
            .ok_or_else(|| "failed to construct RgbImage".to_string())?;
        let dyn_img = DynamicImage::ImageRgb8(img);
        let eng = &*(engine as *const Mutex<OcrEngine>);
        let guard = eng
            .lock()
            .map_err(|_| "ocr engine mutex poisoned".to_string())?;
        let items = guard
            .recognize(&dyn_img)
            .map_err(|e| format!("recognize failed: {e}"))?;

        let lines = items
            .into_iter()
            .filter_map(|item| {
                let text = item.text.trim().to_string();
                if text.is_empty() {
                    return None;
                }
                let r = item.bbox.rect;
                Some(JsonLine {
                    text,
                    x: r.left() as f32,
                    y: r.top() as f32,
                    w: r.width() as f32,
                    h: r.height() as f32,
                    confidence: item.confidence,
                })
            })
            .collect();

        serde_json::to_string(&JsonPayload { lines })
            .map_err(|e| format!("json serialize failed: {e}"))
    }));

    match res {
        Ok(Ok(json_str)) => {
            let cstr = match CString::new(json_str) {
                Ok(c) => c,
                Err(_) => {
                    set_last_error("ocr JSON output contained NUL byte");
                    return -4;
                }
            };
            *out_json_utf8 = cstr.into_raw();
            0
        }
        Ok(Err(msg)) => {
            set_last_error(&msg);
            -2
        }
        Err(_) => {
            set_last_error("panic while running OCR recognition");
            -3
        }
    }
}

#[no_mangle]
pub unsafe extern "C" fn pocr_free_string(ptr: *mut c_char) {
    if !ptr.is_null() {
        let _ = panic::catch_unwind(AssertUnwindSafe(|| {
            drop(CString::from_raw(ptr));
        }));
    }
}
