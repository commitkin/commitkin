FROM rust:1.100.1-bookworm@sha256:544d4010f765adba2f996d292a7c7e17ba6e980e9e55752568d861fa292bd601
RUN rustup target add aarch64-apple-ios && rustc -vV && python3 -c "import tomllib"
