// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.
//
// A Matter lease goes straight to the engine, never through a proxy of the environment: its URL carries a one-shot token
// (Wrapper.md section 14.1, vector V13). Build and run from cpp/lib:
//   c++ -std=c++17 -pthread -Wall -Wextra -pedantic -I. tests/lease_proxy_test.cpp -lcurl -o lease_proxy_test
//   ./lease_proxy_test

#include <arpa/inet.h>
#include <netinet/in.h>
#include <sys/socket.h>
#include <unistd.h>

#include <atomic>
#include <cstdlib>
#include <iostream>
#include <string>
#include <thread>

#include "../wrapper/http.hpp"

namespace {

// A listener on the loopback that answers every connection with one fixed HTTP response and counts the connections.
struct Listener {
    int fd = -1;
    int port = 0;
    std::atomic<int> connections{0};
    std::thread loop;

    explicit Listener(std::string answer) {
        fd = ::socket(AF_INET, SOCK_STREAM, 0);
        int yes = 1;
        ::setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &yes, sizeof(yes));
        sockaddr_in address{};
        address.sin_family = AF_INET;
        address.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
        address.sin_port = 0;
        ::bind(fd, reinterpret_cast<sockaddr*>(&address), sizeof(address));
        socklen_t length = sizeof(address);
        ::getsockname(fd, reinterpret_cast<sockaddr*>(&address), &length);
        port = ntohs(address.sin_port);
        ::listen(fd, 8);
        loop = std::thread([this, answer] {
            for (;;) {
                const int client = ::accept(fd, nullptr, nullptr);
                if (client < 0) return;
                ++connections;
                char buffer[4096];
                std::string request;
                while (request.find("\r\n\r\n") == std::string::npos) {
                    const ssize_t got = ::recv(client, buffer, sizeof(buffer), 0);
                    if (got <= 0) break;
                    request.append(buffer, static_cast<std::size_t>(got));
                }
                ::send(client, answer.data(), answer.size(), 0);
                ::close(client);
            }
        });
    }

    ~Listener() {
        ::shutdown(fd, SHUT_RDWR);
        ::close(fd);
        loop.join();
    }
};

}  // namespace

int main() {
    Listener engine("HTTP/1.1 200 OK\r\nContent-Length: 5\r\nConnection: close\r\n\r\nhello");
    Listener proxy("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
    const std::string proxy_url = "http://127.0.0.1:" + std::to_string(proxy.port);
    for (const char* name : {"http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY"}) {
        ::setenv(name, proxy_url.c_str(), 1);
    }
    ::unsetenv("no_proxy");
    ::unsetenv("NO_PROXY");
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
