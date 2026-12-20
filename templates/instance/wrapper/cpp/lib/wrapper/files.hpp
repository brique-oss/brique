/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

#pragma once

#include <cerrno>
#include <cstdio>
#include <cstdlib>
#include <filesystem>
#include <string>
#include <string_view>
#include <system_error>
#include <fcntl.h>
#include <unistd.h>

namespace wrapper {

// Replace the destination atomically with bytes already serialized by the caller. The file is created readable by its owner only
// (0600, mkstemp), as in every runtime and in the engine; the file and then its directory are synced, so the replacement survives
// a power cut (the directory sync is best effort: some platforms cannot sync a directory).
inline void write_atomic(const std::filesystem::path& target, std::string_view data) {
    std::string temporary = (target.parent_path() / ".brique-write-XXXXXX").string();
    const int fd = ::mkstemp(temporary.data());
    if (fd < 0) throw std::system_error(errno, std::generic_category(), "create temporary file");

    std::FILE* file = ::fdopen(fd, "wb");
    int error = 0;
    if (file == nullptr) {
        error = errno;
        ::close(fd);
    } else {
        if (std::fwrite(data.data(), 1, data.size(), file) != data.size()) error = errno ? errno : EIO;
        if (!error && std::fflush(file) != 0) error = errno;
        if (!error && ::fsync(fd) != 0) error = errno;
        if (std::fclose(file) != 0 && !error) error = errno;
    }
    if (!error && std::rename(temporary.c_str(), target.c_str()) == 0) {
        const std::filesystem::path parent = target.parent_path().empty() ? std::filesystem::path(".") : target.parent_path();
        const int directory = ::open(parent.c_str(), O_RDONLY);
        if (directory >= 0) {
            (void)::fsync(directory);
            ::close(directory);
        }
        return;
    }
    if (!error) error = errno;
    ::unlink(temporary.c_str());
    throw std::system_error(error, std::generic_category(), "replace file");
}

}  // namespace wrapper
