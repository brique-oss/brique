/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

#pragma once

#include <filesystem>
#include <string_view>
#include <system_error>

#include "platform.hpp"

namespace wrapper {

// Replace the destination atomically with bytes already serialized by the caller. The file is created readable by its owner only
// (0600 on macOS and Linux; on Windows the access of its folder), as in every runtime and in the engine; the file and then its
// directory are synced, so the replacement survives a power cut (the directory sync is best effort: some platforms cannot sync a
// directory).
inline void write_atomic(const std::filesystem::path& target, std::string_view data) {
    std::filesystem::path temporary;
    for (int attempt = 0;; ++attempt) {
        temporary = platform::temporary_sibling(target);
        try {
            platform::write_new_private_file(temporary, data, true);
            break;
        } catch (const std::system_error& error) {
            if (error.code() != std::errc::file_exists || attempt == 8) throw;
        }
    }
    try {
        platform::replace_file(temporary, target);
    } catch (...) {
        std::error_code ignored;
        std::filesystem::remove(temporary, ignored);
        throw;
    }
    platform::sync_directory(target.parent_path().empty() ? std::filesystem::path(".") : target.parent_path());
}

}  // namespace wrapper
