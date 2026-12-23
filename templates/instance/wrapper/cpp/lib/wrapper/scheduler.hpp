/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

#pragma once

#include <condition_variable>
#include <system_error>
#include <chrono>
#include <deque>
#include <cstdint>
#include <cstddef>
#include <algorithm>
#include <functional>
#include <future>
#include <memory>
#include <mutex>
#include <string>
#include <stdexcept>
#include <thread>
#include <set>
#include <unordered_map>
#include <vector>

namespace wrapper {

class WorkScheduler;

// A snapshot of the execution slots, for a diagnostic or a metric.
struct SchedulerStats {
    std::size_t max_concurrency = 0, queue_limit = 0, free_slots = 0, active = 0, pending = 0, queued = 0;
    std::size_t refused = 0;   // works refused because the queue was full, since the start
    std::size_t ordered_chains = 0, locks = 0;
    bool accepting = true;
    std::size_t threads = 0;   // the threads of the pool alive: the works running or waiting for a call, and the idle threads
};

// The execution slot the work running on this thread holds, if it runs under a scheduler.
struct WorkLease {
    WorkScheduler* scheduler = nullptr;
    bool holding = false;
};

inline thread_local WorkLease* current_work_lease = nullptr;

// A process-local table of locks shared by short sections on named resources.
class KeyedLocks {
public:
    std::size_t size() {
        std::lock_guard<std::mutex> lock(mu_);
        return entries_.size();
    }

    // The sections that hold the key or wait for it, for a diagnostic or a test: nothing here changes the locks.
    std::size_t sections(const std::string& key) {
        std::lock_guard<std::mutex> lock(mu_);
        const auto found = entries_.find(key);
        return found == entries_.end() ? 0 : found->second.next - found->second.serving;
    }

private:
    // Waits are served in arrival order (FIFO, as in every runtime, Wrapper.md section 14.1.4): each one takes a ticket, and the
    // key goes to the next ticket when it is released, so a newcomer never passes a section that was already waiting. The
    // sections that hold the key or wait for it are next - serving; the entry is erased when none is left.
    struct CriticalEntry {
        std::size_t next = 0;      // the next ticket to give
        std::size_t serving = 0;   // the ticket that holds the key
    };
    std::mutex mu_;
    std::condition_variable changed_;
    std::unordered_map<std::string, CriticalEntry> entries_;

    friend class CriticalSection;
};

// The bounded execution of the wrapper (Wrapper.md section 14): at most max_concurrency works hold an execution slot at once, at
// most queue_limit more wait for one, and the work that asks to be ordered runs after the earlier work of its key.
//
// Threads follow the work that runs, not the work accepted (as Go and Python, whose waiting work costs nothing): an accepted work
// waits in a queue without a thread, and gets one from a pool when it takes a slot. A thread that finished its work takes the next
// one; at most max_concurrency threads stay idle, and an idle thread ends after a while. A work that waits for a call keeps its
// thread, so the threads alive are the works running or waiting for a call. When no thread can be created for a work being
// accepted, the work is refused (the router answers busy) and the wrapper goes on.
class WorkScheduler {
public:
    WorkScheduler(std::size_t max_concurrency, std::size_t queue_limit)
        : max_concurrency_(max_concurrency), queue_limit_(queue_limit) {
        if (max_concurrency_ == 0 || queue_limit_ == 0) {
            throw std::runtime_error("scheduler limits must be positive");
        }
    }

    ~WorkScheduler() {
        close();
        std::unique_lock<std::mutex> lock(mu_);
        stopping_ = true;
        jobs_cv_.notify_all();
        cv_.wait(lock, [this] { return threads_ == 0; });   // no thread of the pool outlives the scheduler it reads
    }

    // With ordered=true the work runs after the work already queued under the same key; with ordered=false it only waits for a
    // free slot, whatever else is queued under its key. False when the queue is full, the scheduler is closed, or no thread can be
    // created to start it now: the work is refused before it runs.
    bool submit(const std::string& key, std::function<void()> work, bool ordered = true) {
        std::lock_guard<std::mutex> lock(mu_);
        if (!accepting_ || pending_ >= max_concurrency_ + queue_limit_) {
            ++refused_;
            return false;
        }
        ++pending_;
        const std::uint64_t id = ++next_id_;
        Queued queued{id, key, ordered, std::move(work)};
        if (ordered) {
            const auto chain = chains_.find(key);
            if (chain != chains_.end()) {
                chain->second.push_back(std::move(queued));   // after the earlier work of its key
                return true;
            }
            chains_[key];
        }
        ready_.push_back(std::move(queued));
        if (dispatch_locked()) return true;
        // No thread could be created: the work is refused if it is still waiting, as when the queue is full.
        for (auto it = ready_.begin(); it != ready_.end(); ++it) {
            if (it->id != id) continue;
            ready_.erase(it);
            --pending_;
            ++refused_;
            if (ordered) advance_chain_locked(key);
            if (pending_ == 0) cv_.notify_all();
            return false;
        }
        return true;
    }

    // Give an execution slot back, and take one again (in turn). Used through SlotYield. A work taking its slot back goes before
    // the queue, being already under way.
    void release_slot() {
        std::lock_guard<std::mutex> lock(mu_);
        --active_;
        cv_.notify_all();
        if (resuming_ == 0) dispatch_locked();
    }

    void acquire_slot() {
        std::unique_lock<std::mutex> lock(mu_);
        ++resuming_;
        cv_.wait(lock, [this] { return active_ < max_concurrency_; });
        ++active_;
        --resuming_;
        if (resuming_ == 0) dispatch_locked();
    }

    SchedulerStats stats() {
        SchedulerStats out;
        {
            std::lock_guard<std::mutex> lock(mu_);
            out.max_concurrency = max_concurrency_;
            out.queue_limit = queue_limit_;
            out.free_slots = max_concurrency_ > active_ ? max_concurrency_ - active_ : 0;
            out.active = active_;
            out.pending = pending_;
            out.queued = pending_ > active_ ? pending_ - active_ : 0;
            out.refused = refused_;
            out.ordered_chains = chains_.size();
            out.accepting = accepting_;
            out.threads = threads_;
        }
        out.locks = critical_.size();
        return out;
    }

    std::size_t queued() const {
        std::lock_guard<std::mutex> lock(mu_);
        return pending_ > active_ ? pending_ - active_ : 0;
    }

    void close() {
        std::unique_lock<std::mutex> lock(mu_);
        accepting_ = false;
        cv_.wait(lock, [this] { return pending_ == 0; });
    }

    // For a test: whether creating a thread fails, as when the system has no more threads to give.
    void refuse_threads_for_test(bool refuse) {
        std::lock_guard<std::mutex> lock(mu_);
        refuse_threads_ = refuse;
    }

    // For a test: the threads created since the start.
    std::size_t threads_created_for_test() const {
        std::lock_guard<std::mutex> lock(mu_);
        return created_;
    }

private:
    struct Queued {
        std::uint64_t id = 0;
        std::string key;
        bool ordered = false;
        std::function<void()> work;
    };

    // Starts the ready works the free slots allow, each on a thread of the pool. False when a thread could not be created: the
    // work stays first in the queue, for the next thread that frees.
    bool dispatch_locked() {
        while (active_ < max_concurrency_ && resuming_ == 0 && !ready_.empty()) {
            if (idle_ <= jobs_.size()) {   // no idle thread left for it: one more
                bool created = !refuse_threads_;
                if (created) {
                    try {
                        std::thread([this] { worker(); }).detach();
                    } catch (const std::system_error&) {
                        created = false;
                    }
                }
                if (!created) return false;
                ++threads_;
                ++created_;
            }
            jobs_.push_back(std::move(ready_.front()));
            ready_.pop_front();
            ++active_;
            jobs_cv_.notify_one();
        }
        return true;
    }

    // The next ordered work of key becomes ready; the key is free when none waits.
    void advance_chain_locked(const std::string& key) {
        const auto chain = chains_.find(key);
        if (chain == chains_.end()) return;
        if (chain->second.empty()) {
            chains_.erase(chain);
            return;
        }
        ready_.push_back(std::move(chain->second.front()));
        chain->second.pop_front();
    }

    // The life of a thread of the pool: the works it is given, until it has been idle for long, enough threads are idle, or the
    // scheduler ends.
    void worker() {
        std::unique_lock<std::mutex> lock(mu_);
        while (true) {
            if (!jobs_.empty()) {
                Queued queued = std::move(jobs_.front());
                jobs_.pop_front();
                lock.unlock();
                run(queued);
                lock.lock();
                continue;
            }
            if (stopping_ || idle_ >= max_concurrency_) break;
            ++idle_;
            const bool woken = jobs_cv_.wait_for(lock, std::chrono::seconds(30), [this] { return !jobs_.empty() || stopping_; });
            --idle_;
            if (!woken) break;
        }
        --threads_;
        cv_.notify_all();
    }

    // Runs one work on the thread that took it; its slot is already counted.
    void run(Queued& queued) {
        WorkLease lease{this, true};
        current_work_lease = &lease;
        try {
            queued.work();
        } catch (...) {
            // Runtime work records its own error; the scheduler keeps progressing.
        }
        current_work_lease = nullptr;
        std::lock_guard<std::mutex> lock(mu_);
        if (lease.holding) --active_;
        --pending_;
        if (queued.ordered) advance_chain_locked(queued.key);
        cv_.notify_all();
        // This thread takes the next ready work itself (its worker loop finds it first): a new thread is only for a slot that
        // no ending work gives to its own thread.
        if (active_ < max_concurrency_ && resuming_ == 0 && !ready_.empty()) {
            jobs_.push_front(std::move(ready_.front()));
            ready_.pop_front();
            ++active_;
        }
        dispatch_locked();
    }

    std::size_t max_concurrency_;
    std::size_t queue_limit_;
    mutable std::mutex mu_;
    std::condition_variable cv_;        // a slot freed, a work finished, a thread ended
    std::condition_variable jobs_cv_;   // a job for an idle thread, or the end
    std::size_t pending_ = 0;           // accepted and not finished: queued, running, or waiting for a call
    std::size_t active_ = 0;            // holding a slot
    std::size_t resuming_ = 0;          // works waiting to take their slot back
    bool accepting_ = true;
    bool stopping_ = false;
    bool refuse_threads_ = false;
    std::size_t refused_ = 0;
    std::uint64_t next_id_ = 0;
    std::deque<Queued> ready_;                                     // free to start, in arrival order, waiting for a slot
    std::unordered_map<std::string, std::deque<Queued>> chains_;   // keys whose ordered work is queued or running, and its successors
    std::deque<Queued> jobs_;                                      // started, waiting for a thread of the pool to take them
    std::size_t idle_ = 0;
    std::size_t threads_ = 0;
    std::size_t created_ = 0;

    KeyedLocks critical_;

    friend class CriticalSection;
};

// Gives the execution slot of the work running on this thread back while the thread waits for the
// answer to a call it made, and takes it back, in turn, when it goes out of scope. Without it, as
// many calls as there are slots, each waiting for a call that needs a slot itself, would wait for
// each other for ever. Outside scheduled work this does nothing.
class SlotYield {
public:
    SlotYield() : lease_(current_work_lease) {
        if (lease_ != nullptr && lease_->holding) {
            lease_->holding = false;
            lease_->scheduler->release_slot();
            yielded_ = true;
        }
    }
    ~SlotYield() {
        if (yielded_) {
            lease_->scheduler->acquire_slot();
            lease_->holding = true;
        }
    }
    SlotYield(const SlotYield&) = delete;
    SlotYield& operator=(const SlotYield&) = delete;

private:
    WorkLease* lease_;
    bool yielded_ = false;
};

// Holds the lock of every key for the length of its scope: a short "read, compute, guarded write" on shared state.
//
// The keys are taken in sorted order, so two sections that name the same keys in a different order cannot wait for each other. A wait
// for a lock that is taken does not hold an execution slot: without that, as many sections waiting for the same key as there are slots
// would stop the wrapper, the one that holds the lock needing a slot itself to make progress. A lock is local to this process and
// reduces conflicts; the guard on the write stays the guarantee. Do not hold it across a long wait.
class CriticalSection {
public:
    CriticalSection(WorkScheduler& scheduler, const std::vector<std::string>& keys)
        : CriticalSection(scheduler.critical_, keys) {}

    CriticalSection(KeyedLocks& locks, const std::vector<std::string>& keys) : locks_(locks) {
        const std::set<std::string> unique(keys.begin(), keys.end());   // sorted and without repetition
        for (const std::string& key : unique) {
            take(key);
            held_.push_back(key);
        }
    }
    ~CriticalSection() { release(); }
    CriticalSection(const CriticalSection&) = delete;
    CriticalSection& operator=(const CriticalSection&) = delete;

private:
    void take(const std::string& key) {
        std::size_t mine = 0;
        {
            std::lock_guard<std::mutex> lock(locks_.mu_);
            auto& entry = locks_.entries_[key];
            mine = entry.next++;
            if (mine == entry.serving) return;
        }
        // the key is taken: wait for this ticket without holding an execution slot (the slot is taken back after the mutex is let go)
        SlotYield waiting_gives_its_slot_back;
        std::unique_lock<std::mutex> lock(locks_.mu_);
        locks_.changed_.wait(lock, [&] { return locks_.entries_[key].serving == mine; });
    }

    void release() {
        {
            std::lock_guard<std::mutex> lock(locks_.mu_);
            for (auto it = held_.rbegin(); it != held_.rend(); ++it) {
                auto found = locks_.entries_.find(*it);
                if (found == locks_.entries_.end()) continue;
                if (++found->second.serving == found->second.next) locks_.entries_.erase(found);
            }
        }
        held_.clear();
        locks_.changed_.notify_all();
    }

    KeyedLocks& locks_;
    std::vector<std::string> held_;
};

}  // namespace wrapper
