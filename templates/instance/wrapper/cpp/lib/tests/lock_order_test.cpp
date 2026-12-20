// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.
//
// The waits for a key are served in arrival order (FIFO, Wrapper.md section 14.1.4, vector V10): a section that waits for a held
// key gets it before the holder, which lets it go and asks for it again at once. The race is run many times, since a lock
// without order loses it only now and then. Build and run from cpp/lib:
//   c++ -std=c++17 -pthread -Wall -Wextra -pedantic -I. tests/lock_order_test.cpp -o lock_order_test
//   ./lock_order_test

#include <iostream>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#include "../wrapper/scheduler.hpp"

static void wait_for_sections(wrapper::KeyedLocks& locks, std::size_t count) {
    while (locks.sections("k") < count) std::this_thread::yield();
}

int main() {
    wrapper::KeyedLocks locks;
    for (int round = 0; round < 200; ++round) {
        std::mutex mu;
        std::vector<std::string> order;
        auto held = std::make_unique<wrapper::CriticalSection>(locks, std::vector<std::string>{"k"});
        std::thread waiter([&] {
            wrapper::CriticalSection section(locks, {"k"});
            std::lock_guard<std::mutex> lock(mu);
            order.push_back("waiter");
        });
        wait_for_sections(locks, 2);   // the waiter waits
        held.reset();
        {
            wrapper::CriticalSection again(locks, {"k"});
            std::lock_guard<std::mutex> lock(mu);
            order.push_back("holder again");
        }
        waiter.join();
        if (order != std::vector<std::string>{"waiter", "holder again"}) {
            std::cerr << "FAIL round " << round << ": " << order[0] << " first\n";
            return 1;
        }
    }
    if (locks.size() != 0) { std::cerr << "FAIL locks left\n"; return 1; }

    std::vector<std::string> order;
    std::mutex mu;
    auto held = std::make_unique<wrapper::CriticalSection>(locks, std::vector<std::string>{"k"});
    std::vector<std::thread> waiters;
    std::size_t expected = 1;
    for (const std::string name : {"w1", "w2", "w3"}) {
        waiters.emplace_back([&, name] {
            wrapper::CriticalSection section(locks, {"k"});
            std::lock_guard<std::mutex> lock(mu);
            order.push_back(name);
        });
        wait_for_sections(locks, ++expected);   // each one waits before the next arrives
    }
    held.reset();
    for (auto& waiter : waiters) waiter.join();
    if (order != std::vector<std::string>{"w1", "w2", "w3"}) { std::cerr << "FAIL three waits out of order\n"; return 1; }
    std::cout << "lock order: waits are served in arrival order\n";
    return 0;
}
