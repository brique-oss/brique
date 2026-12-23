// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.
//
// A lease is answered by the engine itself: a redirect is refused, never followed, and no error repeats the lease URL,
// which carries a one-shot token (as in every runtime). Build and run from cpp/lib:
//   c++ -std=c++17 -pthread -Wall -Wextra -pedantic -I. tests/lease_redirect_test.cpp -lcurl -o lease_redirect_test
//   ./lease_redirect_test

#include <atomic>
#include <iostream>
#include <string>
#include <thread>

#include "../wrapper/http.hpp"
#include "test_platform.hpp"

namespace {

const std::string token = "one-shot-lease-token-0123456789";

// A server that redirects every request to /elsewhere and counts the requests that reach /elsewhere.
struct Redirecting {
    wrapper::platform::socket_t fd = wrapper::platform::invalid_socket;
    int port = 0;
    std::atomic<int> followed{0};
    std::thread loop;

    Redirecting() {
        fd = test::listen_loopback(port);
        loop = std::thread([this] {
            for (;;) {
                const wrapper::platform::socket_t client = ::accept(fd, nullptr, nullptr);
                if (client == wrapper::platform::invalid_socket) return;
                char buffer[4096];
                std::string request;
                while (request.find("\r\n\r\n") == std::string::npos) {
                    const long got = wrapper::platform::receive_some(client, buffer, sizeof(buffer));
                    if (got <= 0) break;
                    request.append(buffer, static_cast<std::size_t>(got));
                }
                std::string answer;
                if (request.find(" /elsewhere") != std::string::npos) {
                    ++followed;
                    answer = "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}";
                } else {
                    answer = "HTTP/1.1 307 Temporary Redirect\r\nLocation: /elsewhere\r\nContent-Length: 0\r\nConnection: close\r\n\r\n";
                }
                wrapper::platform::send_some(client, answer.data(), answer.size());
                wrapper::platform::close_socket(client);
            }
        });
    }

    ~Redirecting() {
        test::close_listener(fd);
        loop.join();
    }
};

}  // namespace

int main() {
    int failures = 0;
    {
        Redirecting engine;
        const std::string lease = "http://127.0.0.1:" + std::to_string(engine.port) + "/lease?tok=" + token;
        for (const char* method : {"GET", "PUT"}) {
            const wrapper::http::Response answer = wrapper::http::request(method, lease, "data", 1024U, false, 5L);
            if (answer.status != 307) {
                std::cerr << "FAIL: " << method << " answered " << answer.status << ", want the redirect itself\n";
                ++failures;
            }
            try {
                wrapper::http::request(method, lease, "data", 1024U, true, 5L);
                std::cerr << "FAIL: " << method << ": a redirect must be refused\n";
                ++failures;
            } catch (const std::exception&) {
            }
        }
        if (engine.followed.load() != 0) {
            std::cerr << "FAIL: a redirect was followed\n";
            ++failures;
        }
    }
    int closed = 0;
    test::close_listener(test::listen_loopback(closed));
    for (const std::string& base : {"http://127.0.0.1:" + std::to_string(closed), std::string("http://engine.invalid")}) {
        try {
            wrapper::http::request("GET", base + "/lease?tok=" + token, "", 1024U, true, 5L);
            std::cerr << "FAIL: " << base << ": the lease must fail\n";
            ++failures;
        } catch (const std::exception& error) {
            const std::string text = error.what();
            if (text.find(token) != std::string::npos || text.find("/lease") != std::string::npos) {
                std::cerr << "FAIL: " << base << ": the error repeats the lease URL: " << text << "\n";
                ++failures;
            }
        }
    }
    if (failures != 0) return 1;
    std::cout << "lease_redirect_test: OK\n";
    return 0;
}
