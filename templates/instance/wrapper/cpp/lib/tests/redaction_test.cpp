// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.
//
// A failed connection never writes the launch secret: the wrapper URL carries it in /k/<secret>/, and the error, which the
// wrapper logs, keeps only the cause (Wrapper.md section 14, vector V12). Build and run from cpp/lib:
//   c++ -std=c++17 -pthread -Wall -Wextra -pedantic -I. tests/redaction_test.cpp -lcurl -o redaction_test
//   ./redaction_test

#include <iostream>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "../wrapper/ws_client.hpp"
#include "test_platform.hpp"

int main() {
    const std::string secret = "v12-launch-secret-0123456789abcdef";
    int refused_port = 0;
    wrapper::platform::close_socket(test::listen_loopback(refused_port));
    int rejecting_port = 0;
    const wrapper::platform::socket_t rejecting = test::listen_loopback(rejecting_port);
    std::thread server([rejecting] {
        for (;;) {
            const wrapper::platform::socket_t client = ::accept(rejecting, nullptr, nullptr);
            if (client == wrapper::platform::invalid_socket) return;
            char buffer[4096];
            (void)wrapper::platform::receive_some(client, buffer, sizeof(buffer));
            const std::string answer = "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n";
            (void)wrapper::platform::send_some(client, answer.data(), answer.size());
            wrapper::platform::close_socket(client);
        }
    });
    const std::vector<std::pair<std::string, std::string>> cases = {
        {"refused", "ws://127.0.0.1:" + std::to_string(refused_port) + "/k/" + secret + "/ws"},
        {"handshake refused", "ws://127.0.0.1:" + std::to_string(rejecting_port) + "/k/" + secret + "/ws"},
        {"no port", "ws://engine.invalid/k/" + secret + "/ws"},
        {"not ws", "wss://127.0.0.1:1/k/" + secret + "/ws"},
    };
    int failures = 0;
    for (const auto& [name, url] : cases) {
        try {
            wrapper::WSClient client;
            client.connect(url);
            std::cerr << "FAIL: " << name << ": the connection succeeded\n";
            ++failures;
        } catch (const std::exception& error) {
            const std::string text = error.what();
            if (text.find("/k/") != std::string::npos || text.find(secret) != std::string::npos) {
                std::cerr << "FAIL: " << name << ": the error carries the launch secret: " << text << "\n";
                ++failures;
            }
        }
    }
    test::close_listener(rejecting);
    server.join();
    if (failures != 0) return 1;
    std::cout << "redaction_test: OK\n";
    return 0;
}
