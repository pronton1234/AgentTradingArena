fn main() {
    let cpp = std::path::Path::new("../../cpp");
    cxx_build::bridge("src/ffi.rs")
        .file(cpp.join("src/bridge.cpp"))
        .file(cpp.join("src/fills.cpp"))
        .file(cpp.join("src/metrics.cpp"))
        .include(cpp.join("include"))
        .std("c++17")
        .flag_if_supported("-O2")
        .compile("arena_kernels");

    println!("cargo:rerun-if-changed=src/ffi.rs");
    for f in [
        "src/bridge.cpp",
        "src/fills.cpp",
        "src/metrics.cpp",
        "include/arena/bridge.h",
        "include/arena/fills.h",
        "include/arena/metrics.h",
    ] {
        println!("cargo:rerun-if-changed={}", cpp.join(f).display());
    }
}
