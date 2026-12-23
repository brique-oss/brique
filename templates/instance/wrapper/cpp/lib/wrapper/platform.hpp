/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

#pragma once

// What differs between macOS, Linux and Windows, in one place: the TCP socket to the engine and the files the
// runtime writes. Everything else in the library is standard C++. On Windows the program links ws2_32 (and libcurl);
// see cpp_wrapper.md.

#include <cerrno>
#include <chrono>
#include <climits>
#include <cstddef>
#include <cstdio>
#include <filesystem>
#include <mutex>
#include <random>
#include <stdexcept>
#include <string>
#include <string_view>
#include <system_error>
#include <thread>

#if defined(_WIN32)
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif
#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>
#include <fcntl.h>
#include <io.h>
#include <sys/stat.h>
#if defined(_MSC_VER)
#pragma comment(lib, "ws2_32.lib")
#endif
#else
#include <arpa/inet.h>
#include <fcntl.h>
#include <netdb.h>
#include <sys/socket.h>
#include <unistd.h>
#endif

namespace wrapper::platform {

// ---- TCP socket ------------------------------------------------------------------------------------------------

#if defined(_WIN32)
using socket_t = SOCKET;
inline const socket_t invalid_socket = INVALID_SOCKET;

// Winsock must be started once per process before any socket call.
inline void start_sockets() {
    static std::once_flag once;
    static int result = 0;
    std::call_once(once, [] {
        WSADATA data;
        result = ::WSAStartup(MAKEWORD(2, 2), &data);
    });
    if (result != 0) throw std::runtime_error("Winsock initialization failed");
}

inline void close_socket(socket_t socket) { ::closesocket(socket); }

// send and recv take an int length on Windows: a larger buffer is sent or read in several calls by the caller's loop.
inline long send_some(socket_t socket, const char* data, std::size_t size) {
    const int chunk = size > static_cast<std::size_t>(INT_MAX) ? INT_MAX : static_cast<int>(size);
    return ::send(socket, data, chunk, 0);
}

inline long receive_some(socket_t socket, char* data, std::size_t size) {
    const int chunk = size > static_cast<std::size_t>(INT_MAX) ? INT_MAX : static_cast<int>(size);
    return ::recv(socket, data, chunk, 0);
}

inline bool interrupted() { return ::WSAGetLastError() == WSAEINTR; }

inline std::string resolver_error(int code) {
    return "error " + std::to_string(code);
}
#else
using socket_t = int;
inline const socket_t invalid_socket = -1;

inline void start_sockets() {}

inline void close_socket(socket_t socket) { ::close(socket); }

inline long send_some(socket_t socket, const char* data, std::size_t size) {
    return static_cast<long>(::send(socket, data, size, 0));
}

inline long receive_some(socket_t socket, char* data, std::size_t size) {
    return static_cast<long>(::recv(socket, data, size, 0));
}

inline bool interrupted() { return errno == EINTR; }

inline std::string resolver_error(int code) { return ::gai_strerror(code); }
#endif

// connect_tcp opens a TCP connection to host:port, trying every address the resolver gives.
inline socket_t connect_tcp(const std::string& host, const std::string& port) {
    start_sockets();
    addrinfo hints{};
    hints.ai_family = AF_UNSPEC;
    hints.ai_socktype = SOCK_STREAM;
    addrinfo* result = nullptr;
    const int rc = ::getaddrinfo(host.c_str(), port.c_str(), &hints, &result);
    if (rc != 0) {
        throw std::runtime_error("getaddrinfo failed for " + host + ":" + port + ": " + resolver_error(rc));
    }
    socket_t socket = invalid_socket;
    for (addrinfo* rp = result; rp != nullptr; rp = rp->ai_next) {
        socket = ::socket(rp->ai_family, rp->ai_socktype, rp->ai_protocol);
        if (socket == invalid_socket) continue;
#if defined(_WIN32)
        const int length = static_cast<int>(rp->ai_addrlen);
#else
        const socklen_t length = rp->ai_addrlen;
#endif
        if (::connect(socket, rp->ai_addr, length) == 0) break;
        close_socket(socket);
        socket = invalid_socket;
    }
    ::freeaddrinfo(result);
    if (socket == invalid_socket) {
        throw std::runtime_error("tcp connect failed for " + host + ":" + port);
    }
    return socket;
}

// ---- Files -----------------------------------------------------------------------------------------------------

// write_new_private_file creates path, which must not exist, and writes data into it. On macOS and Linux the file is
// readable by its owner only from its creation (0600), as in every runtime and in the engine; on Windows it takes the
// access of its folder, which the engine protects. With sync, the bytes reach the disk before it returns.
inline void write_new_private_file(const std::filesystem::path& path, std::string_view data, bool sync) {
#if defined(_WIN32)
    const int fd = ::_wopen(path.c_str(), _O_WRONLY | _O_CREAT | _O_EXCL | _O_BINARY | _O_NOINHERIT, _S_IREAD | _S_IWRITE);
#else
    const int fd = ::open(path.c_str(), O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC, 0600);
#endif
    if (fd < 0) throw std::system_error(errno, std::generic_category(), "create " + path.string());
    int error = 0;
    std::size_t written = 0;
    while (!error && written < data.size()) {
#if defined(_WIN32)
        const std::size_t left = data.size() - written;
        const int n = ::_write(fd, data.data() + written, left > static_cast<std::size_t>(INT_MAX) ? INT_MAX : static_cast<unsigned>(left));
#else
        const long n = static_cast<long>(::write(fd, data.data() + written, data.size() - written));
        if (n < 0 && errno == EINTR) continue;
#endif
        if (n <= 0) error = errno ? errno : EIO;
        else written += static_cast<std::size_t>(n);
    }
#if defined(_WIN32)
    if (!error && sync && ::_commit(fd) != 0) error = errno;
    if (::_close(fd) != 0 && !error) error = errno;
#else
    if (!error && sync && ::fsync(fd) != 0) error = errno;
    if (::close(fd) != 0 && !error) error = errno;
#endif
    if (error) {
        std::error_code ignored;
        std::filesystem::remove(path, ignored);
        throw std::system_error(error, std::generic_category(), "write " + path.string());
    }
}

// replace_file puts from in the place of to, atomically: a reader sees the old file or the new one, never a part.
// Windows cannot replace a file another process holds open (the engine reading it, an antivirus, the indexer): the
// replacement is retried for about two seconds there, as the engine does.
inline void replace_file(const std::filesystem::path& from, const std::filesystem::path& to) {
#if defined(_WIN32)
    static const int delays_ms[] = {5, 10, 20, 50, 100, 200, 400, 600, 800};
    for (std::size_t attempt = 0;; ++attempt) {
        if (::MoveFileExW(from.c_str(), to.c_str(), MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH)) return;
        const DWORD code = ::GetLastError();
        const bool held = code == ERROR_SHARING_VIOLATION || code == ERROR_ACCESS_DENIED || code == ERROR_LOCK_VIOLATION;
        if (!held || attempt >= sizeof(delays_ms) / sizeof(delays_ms[0])) {
            throw std::system_error(static_cast<int>(code), std::system_category(), "replace " + to.string());
        }
        std::this_thread::sleep_for(std::chrono::milliseconds(delays_ms[attempt]));
    }
#else
    if (std::rename(from.c_str(), to.c_str()) != 0) {
        throw std::system_error(errno, std::generic_category(), "replace " + to.string());
    }
#endif
}

// sync_directory makes a rename in directory durable. Best effort: Windows cannot open a directory for that, and
// MOVEFILE_WRITE_THROUGH already waits for the rename there.
inline void sync_directory(const std::filesystem::path& directory) {
#if !defined(_WIN32)
    const int fd = ::open(directory.c_str(), O_RDONLY | O_CLOEXEC);
    if (fd >= 0) {
        (void)::fsync(fd);
        ::close(fd);
    }
#else
    (void)directory;
#endif
}

// temporary_sibling is a name next to target that no other writer picks: a hidden prefix and 64 random bits.
inline std::filesystem::path temporary_sibling(const std::filesystem::path& target) {
    static constexpr char hex[] = "0123456789abcdef";
    std::random_device random;
    std::string suffix(16, '0');
    for (char& ch : suffix) ch = hex[random() & 0xF];
    return target.parent_path() / (".brique-write-" + suffix);
}

}  // namespace wrapper::platform
