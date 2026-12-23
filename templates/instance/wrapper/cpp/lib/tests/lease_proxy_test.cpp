// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.
//
// A Matter lease goes straight to the engine, never through a proxy of the environment: its URL carries a one-shot token
// (Wrapper.md section 14.1, vector V13). Build and run from cpp/lib:
//   c++ -std=c++17 -pthread -Wall -Wextra -pedantic -I. tests/lease_proxy_test.cpp -lcurl -o lease_proxy_test
//   ./lease_proxy_test

#include <atomic>
#include <cstdlib>
#include <iostream>
#include <string>
#include <thread>

#include "../wrapper/http.hpp"
#include "test_platform.hpp"

namespace {

// A listener on the loopback that answers every connection with one fixed HTTP response and counts the connections.
struct Listener {
    wrapper::platform::socket_t fd = wrapper::platform::invalid_socket;
    int port = 0;
    std::atomic<int> connections{0};
    std::thread loop;

    explicit Listener(std::string answer) {
        fd = test::listen_loopback(port);
        loop = std::thread([this, answer] {
            for (;;) {
                const wrapper::platform::socket_t client = ::accept(fd, nullptr, nullptr);
                if (client == wrapper::platform::invalid_socket) return;
                ++connections;
                char buffer[4096];
                std::string request;
                while (request.find("\r\n\r\n") == std::string::npos) {
                    const long got = wrapper::platform::receive_some(client, buffer, sizeof(buffer));
                    if (got <= 0) break;
                    request.append(buffer, static_cast<std::size_t>(got));
                }
                wrapper::platform::send_some(client, answer.data(), answer.size());
                wrapper::platform::close_socket(client);
            }
        });
    }

    ~Listener() {
        test::close_listener(fd);
        loop.join();
    }
};

}  // namespace

int main() {
    Listener engine("HTTP/1.1 200 OK\r\nContent-Length: 5\r\nConnection: close\r\n\r\nhello");
    Listener proxy("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
    const std::string proxy_url = "http://127.0.0.1:" + std::to_string(proxy.port);
    for (const char* name : {"http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY"}) {
        test::set_env(name, proxy_url);
    }
    test::unset_env("no_proxy");
    test::unset_env("NO_PROXY");
    const std::string lease = "http://127.0.0.1:" + std::to_string(engine.port) + "/lease?tok=one-shot";
    int failures = 0;
    try {
        const wrapper::http::Response response = wrapper::http::request("GET", lease, "", 1024U, false, 5L);
        if (response.status != 200 || response.body != "hello") {
            std::cerr << "FAIL: the lease answered " << response.status << "\n";
            ++failures;
        }
    } catch (const std::exception& error) {
        std::cerr << "FAIL: the lease failed: " << error.what() << "\n";
        ++failures;
    }
    if (proxy.connections.load() != 0) {
        std::cerr << "FAIL: the lease went through the proxy of the environment\n";
        ++failures;
    }
    if (failures != 0) return 1;
    std::cout << "lease_proxy_test: OK\n";
    return 0;
}
