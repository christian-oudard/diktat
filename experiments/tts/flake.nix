{
  description = "Text to speech experiments";

  # Its own flake so diktat's lock and build never see these inputs.
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  inputs.breeze.url = "github:HoppouAI/Breeze-TTS-2.cpp";
  inputs.breeze.inputs.nixpkgs.follows = "nixpkgs";

  outputs =
    { nixpkgs, breeze, ... }:
    let
      system = "x86_64-linux";
      pkgs = nixpkgs.legacyPackages.${system};
    in
    {
      devShells.${system}.default = pkgs.mkShell {
        packages = [
          breeze.packages.${system}.default
          pkgs.python312
          pkgs.uv
          # Only the command: the Python package itself would put its own
          # interpreter's site-packages on PYTHONPATH, and the 3.12 venvs uv
          # builds would then build wheels against them.
          (pkgs.writeShellScriptBin "hf" ''exec ${pkgs.python3Packages.huggingface-hub}/bin/hf "$@"'')
          pkgs.git-lfs
          pkgs.ffmpeg
          pkgs.sox
          pkgs.time
        ];
        # PyTorch wheels bundle the CUDA runtime but load the driver's
        # libcuda.so, plus libstdc++ and zlib, from the library path.
        # torchcodec loads FFmpeg's libraries too, and only up to version 8.
        LD_LIBRARY_PATH = "/run/opengl-driver/lib:${
          pkgs.lib.makeLibraryPath [
            pkgs.stdenv.cc.cc.lib
            pkgs.zlib
            pkgs.libGL
            pkgs.glib
            pkgs.ffmpeg_8.lib
          ]
        }";
        # Triton finds libcuda through /sbin/ldconfig, which NixOS lacks.
        TRITON_LIBCUDA_PATH = "/run/opengl-driver/lib";
        UV_PYTHON = "${pkgs.python312}/bin/python3";
        UV_PYTHON_DOWNLOADS = "never";
      };
    };
}
