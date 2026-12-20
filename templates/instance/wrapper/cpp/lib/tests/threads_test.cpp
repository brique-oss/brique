// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.
//
// The threads follow the running works (Wrapper.md section 14, vector V11): a work waiting in the queue holds no thread, and
// a work whose thread cannot be created is refused (busy) while the wrapper goes on. Build and run from cpp/lib:
//   c++ -std=c++17 -pthread -Wall -Wextra -pedantic -I. tests/threads_test.cpp -o threads_test
//   ./threads_test

#include <atomic>
#include <chrono>
#include <condition_variable>
#include <iostream>
#include <mutex>
#include <string>
#include <thread>

#include "../wrapper/scheduler.hpp"

static int failures = 0;

static void check(bool ok, const std::string& what) {
    if (!ok) {
        ++failures;
        std::cerr << "FAIL: " << what << "\n";
    }
}

template <typename Predicate>
static bool wait_until(Predicate done) {
    const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(10);
    while (!done()) {
        if (std::chrono::steady_clock::now() > deadline) return false;
        std::this_thread::sleep_for(std::chrono::milliseconds(2));
    }
    return true;
}

static void queued_works_hold_no_thread() {
    wrapper::WorkScheduler scheduler(2, 1000);
    std::mutex mu;
    std::condition_variable cv;
    bool open = false;
    std::atomic<int> ran{0};
    auto blocking = [&] {
        std::unique_lock<std::mutex> lock(mu);
        cv.wait(lock, [&] { return open; });
        ++ran;
    };
    for (int i = 0; i < 502; ++i) check(scheduler.submit("w" + std::to_string(i), blocking, false), "a work is accepted");
    check(wait_until([&] { return scheduler.stats().active == 2; }), "two works run");
    const wrapper::SchedulerStats stats = scheduler.stats();
    check(stats.queued == 500, "500 works wait in the queue");
    check(stats.threads <= 2, "the queued works hold no thread (threads=" + std::to_string(stats.threads) + ")");
    {
        std::lock_guard<std::mutex> lock(mu);
        open = true;
    }
    cv.notify_all();
    check(wait_until([&] { return ran.load() == 502; }), "every work runs");
    check(scheduler.stats().threads <= 2, "the idle threads stay bounded by max_concurrency");
}

static void a_thread_that_cannot_be_created_refuses_the_work() {
    wrapper::WorkScheduler scheduler(2, 10);
    scheduler.refuse_threads_for_test(true);
    std::atomic<int> ran{0};
    check(!scheduler.submit("a", [&] { ++ran; }, false), "the work is refused");
    wrapper::SchedulerStats stats = scheduler.stats();
    check(stats.refused == 1, "the refusal is counted");
    check(stats.pending == 0, "the refused work is not pending");
    check(stats.threads == 0, "no thread is left behind");
    scheduler.refuse_threads_for_test(false);
    check(scheduler.submit("b", [&] { ++ran; }, false), "the next work is accepted");
    check(wait_until([&] { return ran.load() == 1; }), "the wrapper goes on");
    check(ran.load() == 1, "the refused work never ran");
}

int main() {
    queued_works_hold_no_thread();
    a_thread_that_cannot_be_created_refuses_the_work();
    if (failures != 0) return 1;
    std::cout << "threads_test: OK\n";
    return 0;
}
