use std::{env, path::PathBuf};

fn main() {
    println!("cargo:rerun-if-changed=ui/loading.slint");
    println!("cargo:rerun-if-changed=build.rs");
    slint_build::compile("ui/loading.slint").expect("compile loading screen");

    let sdl_functions = [
        "SDL_InitSubSystem",
        "SDL_Quit",
        "SDL_SetHint",
        "SDL_GetError",
        "SDL_CreateWindow",
        "SDL_DestroyWindow",
        "SDL_ShowWindow",
        "SDL_HideWindow",
        "SDL_GetWindowSizeInPixels",
        "SDL_GetWindowSize",
        "SDL_CreateRenderer",
        "SDL_DestroyRenderer",
        "SDL_SetRenderDrawColor",
        "SDL_RenderClear",
        "SDL_CreateTexture",
        "SDL_DestroyTexture",
        "SDL_UpdateTexture",
        "SDL_UpdateYUVTexture",
        "SDL_UpdateNVTexture",
        "SDL_RenderTexture",
        "SDL_CreateProperties",
        "SDL_SetNumberProperty",
        "SDL_DestroyProperties",
        "SDL_CreateTextureWithProperties",
        "SDL_RenderPresent",
        "SDL_PollEvent",
        "SDL_StartTextInput",
        "SDL_SetClipboardText",
        "SDL_GetClipboardText",
        "SDL_free",
        "SDL_GetModState",
        "SDL_SetTextureScaleMode",
        "SDL_OpenAudioDeviceStream",
        "SDL_PutAudioStreamData",
        "SDL_DestroyAudioStream",
        "SDL_ResumeAudioStreamDevice",
        "SDL_GetAudioStreamQueued",
        "SDL_ClearAudioStream",
    ];
    let ff_functions = [
        "avcodec_find_decoder",
        "avcodec_alloc_context3",
        "avcodec_free_context",
        "avcodec_open2",
        "avcodec_send_packet",
        "avcodec_receive_frame",
        "avcodec_parameters_alloc",
        "avcodec_parameters_free",
        "avcodec_parameters_to_context",
        "av_hwdevice_ctx_create",
        "av_hwframe_transfer_data",
        "av_packet_alloc",
        "av_packet_free",
        "av_packet_unref",
        "av_new_packet",
        "av_frame_alloc",
        "av_frame_free",
        "av_frame_unref",
        "swr_alloc_set_opts2",
        "swr_init",
        "swr_convert",
        "swr_free",
        "av_channel_layout_default",
        "av_channel_layout_uninit",
    ];
    let pattern = |list: &[&str]| format!("^({})$", list.join("|"));
    let bindings = bindgen::Builder::default()
        .header_contents(
            "breadpair_ffi.h",
            r#"
#include <SDL3/SDL.h>
#include <libavcodec/avcodec.h>
#include <libavutil/avutil.h>
#include <libavutil/channel_layout.h>
#include <libavutil/frame.h>
#include <libavutil/hwcontext.h>
#include <libavutil/imgutils.h>
#include <libavutil/opt.h>
#include <libswresample/swresample.h>
"#,
        )
        .allowlist_function(pattern(&sdl_functions))
        .allowlist_function(pattern(&ff_functions))
        .allowlist_type("SDL_.*")
        .allowlist_type("AV.*")
        .allowlist_type("Swr.*")
        .allowlist_var("(SDL_|SDLK_|AV_|SWR_).*")
        .derive_default(true)
        .generate()
        .expect("generate SDL and FFmpeg bindings");
    let out = PathBuf::from(env::var("OUT_DIR").unwrap());
    bindings
        .write_to_file(out.join("ffi.rs"))
        .expect("write bindings");
    println!("cargo:rustc-link-lib=SDL3");
    println!("cargo:rustc-link-lib=avcodec");
    println!("cargo:rustc-link-lib=avutil");
    println!("cargo:rustc-link-lib=swresample");
}
