FROM rust:1.98.1-bookworm@sha256:c49256cbe5ea0188bc658a689500d70c41eb51f009a7a7be209caf60a944f3ec AS rust
FROM silkeh/clang:16-bookworm@sha256:ba59ba64ef69644484334a6cf1976ac5916074d4cef7b83b2ff2e6b371b219c8
COPY --from=rust /usr/local/rustup/toolchains/1.98.1-x86_64-unknown-linux-gnu /opt/rust
ENV PATH=/opt/rust/bin:/usr/lib/llvm-16/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin LIBCLANG_PATH=/usr/lib/llvm-16/lib
RUN rustc --version && cargo --version && clang --version && python3 -c "import tomllib" && test -f /usr/lib/llvm-16/lib/libclang.so.1
ENTRYPOINT []
