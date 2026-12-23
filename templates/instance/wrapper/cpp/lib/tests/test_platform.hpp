// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.
//
// What the tests need that differs between macOS, Linux and Windows: the environment, and a loopback listener that
// plays the engine.

#pragma once

#include <cstdlib>
#include <string>

#include "../wrapper/platform.hpp"

namespace test {

inline void set_env(const std::string& name_value, const std::string& value) {
    const char* name = name_value.c_str();
#if defined(_WIN32)
    ::_putenv_s(name, value.c_str());
#else
    ::setenv(name, value.c_str(), 1);
#endif
}

inline void unset_env(const std::string& name_value) {
    const char* name = name_value.c_str();
#if defined(_WIN32)
    ::_putenv_s(name, "");
#else
    ::unsetenv(name);
#endif
}

#if defined(_WIN32)
using socklen = int;
inline void shutdown_socket(wrapper::platform::socket_t socket) { ::shutdown(socket, SD_BOTH); }
#else
using socklen = socklen_t;
inline void shutdown_socket(wrapper::platform::socket_t socket) { ::shutdown(socket, SHUT_RDWR); }
#endif

// listen_loopback opens a TCP listener on 127.0.0.1 on a free port, written to port.
inline wrapper::platform::socket_t listen_loopback(int& port) {
    wrapper::platform::start_sockets();
    const wrapper::platform::socket_t socket = ::socket(AF_INET, SOCK_STREAM, 0);
    sockaddr_in address{};
    address.sin_family = AF_INET;
    address.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    address.sin_port = 0;
    ::bind(socket, reinterpret_cast<sockaddr*>(&address), sizeof(address));
    socklen length = sizeof(address);
    ::getsockname(socket, reinterpret_cast<sockaddr*>(&address), &length);
    port = ntohs(address.sin_port);
    ::listen(socket, 8);
    return socket;
}

// close_listener stops a listener whose accept loop runs in another thread: the accept fails and the loop returns.
inline void close_listener(wrapper::platform::socket_t socket) {
    shutdown_socket(socket);
    wrapper::platform::close_socket(socket);
}

}  // namespace test
