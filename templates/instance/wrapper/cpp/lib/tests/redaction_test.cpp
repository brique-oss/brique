// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.
//
// A failed connection never writes the launch secret: the wrapper URL carries it in /k/<secret>/, and the error, which the
// wrapper logs, keeps only the cause (Wrapper.md section 14, vector V12). Build and run from cpp/lib:
//   c++ -std=c++17 -pthread -Wall -Wextra -pedantic -I. tests/redaction_test.cpp -lcurl -o redaction_test
//   ./redaction_test

#include <arpa/inet.h>
#include <netinet/in.h>
#include <sys/socket.h>
#include <unistd.h>

#include <iostream>
#include <string>
#include <thread>
#include <utility>
#include <vector>

#include "../wrapper/ws_client.hpp"

namespace {

int listener(int& port) {
    const int fd = ::socket(AF_INET, SOCK_STREAM, 0);
    sockaddr_in address{};
    address.sin_family = AF_INET;
    address.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    ::bind(fd, reinterpret_cast<sockaddr*>(&address), sizeof(address));
    socklen_t length = sizeof(address);
    ::getsockname(fd, reinterpret_cast<sockaddr*>(&address), &length);
    port = ntohs(address.sin_port);
    ::listen(fd, 8);
    return fd;
}

}  // namespace

int main() {
    const std::string secret = "v12-launch-secret-0123456789abcdef";
    int refused_port = 0;
    ::close(listener(refused_port));
    int rejecting_port = 0;
    const int rejecting = listener(rejecting_port);
    std::thread server([rejecting] {
        for (;;) {
            const int client = ::accept(rejecting, nullptr, nullptr);
            if (client < 0) return;
            char buffer[4096];
            (void)::recv(client, buffer, sizeof(buffer), 0);
            const std::string answer = "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n";
            (void)::send(client, answer.data(), answer.size(), 0);
            ::close(client);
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
    ::shutdown(rejecting, SHUT_RDWR);
    ::close(rejecting);
    server.join();
    if (failures != 0) return 1;
    std::cout << "redaction_test: OK\n";
    return 0;
}
