// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.
//
// A thread that ends a work takes the next ready one itself: queued works never make a new thread each (Wrapper.md section 14,
// vector V11), and once every work is over no more threads stay than the concurrency. Build and run from cpp/lib:
//   c++ -std=c++17 -pthread -Wall -Wextra -pedantic -I. tests/thread_reuse_test.cpp -o thread_reuse_test
//   ./thread_reuse_test

#include <atomic>
#include <condition_variable>
#include <iostream>
#include <mutex>
#include <string>

#include "../wrapper/scheduler.hpp"

int main() {
    std::size_t created = 0, alive = 0;
    std::atomic<int> ran{0};
    {
        wrapper::WorkScheduler scheduler(2, 1000);
        std::mutex mu;
        std::condition_variable cv;
        bool open = false;
        for (int i = 0; i < 2; ++i) {
            scheduler.submit("busy", [&] {
                std::unique_lock<std::mutex> lock(mu);
                cv.wait(lock, [&] { return open; });
                ++ran;
            }, false);
        }
        for (int i = 0; i < 300; ++i) {
            scheduler.submit("k" + std::to_string(i % 7), [&] { ++ran; }, i % 2 == 0);
        }
        {
            std::lock_guard<std::mutex> lock(mu);
            open = true;
        }
        cv.notify_all();
        scheduler.close();
        created = scheduler.threads_created_for_test();
        alive = scheduler.stats().threads;
    }
    int failures = 0;
    if (ran.load() != 302) { std::cerr << "FAIL: " << ran.load() << " works ran, want 302\n"; ++failures; }
    if (created != 2) { std::cerr << "FAIL: " << created << " threads created, want the 2 of the first works\n"; ++failures; }
    if (alive > 2) { std::cerr << "FAIL: " << alive << " threads once every work is over\n"; ++failures; }
    if (failures != 0) return 1;
    std::cout << "thread_reuse_test: OK\n";
    return 0;
}
