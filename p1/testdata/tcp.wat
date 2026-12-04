(module
  (import "wasi_snapshot_preview1" "sock_accept"
    (func $accept (param i32 i32 i32) (result i32)))
  (import "wasi_snapshot_preview1" "sock_recv"
    (func $receive (param i32 i32 i32 i32 i32 i32) (result i32)))
  (import "wasi_snapshot_preview1" "sock_send"
    (func $send (param i32 i32 i32 i32 i32) (result i32)))
  (import "wasi_snapshot_preview1" "sock_shutdown"
    (func $shutdown (param i32 i32) (result i32)))
  (import "wasi_snapshot_preview1" "fd_filestat_get"
    (func $stat (param i32 i32) (result i32)))
  (import "wasi_snapshot_preview1" "fd_close"
    (func $close (param i32) (result i32)))
  (import "wasi_snapshot_preview1" "poll_oneoff"
    (func $poll (param i32 i32 i32 i32) (result i32)))
  (import "wasi_snapshot_preview1" "proc_exit" (func $exit (param i32)))
  (memory (export "memory") 1)
  (data (i32.const 64) "pong")

  (func $ok (param $errno i32)
    (if (local.get $errno) (then (call $exit (i32.add (i32.const 100) (local.get $errno))))))
  (func $check-message
    (if (i32.ne (i32.load (i32.const 4)) (i32.const 4)) (then unreachable))
    (if (i32.ne (i32.load (i32.const 32)) (i32.const 0x676e6970)) (then unreachable)))

  (func (export "_start")
    (local $client i32)
    (call $ok (call $accept (i32.const 3) (i32.const 0) (i32.const 0)))
    (local.set $client (i32.load (i32.const 0)))

    (call $ok (call $stat (local.get $client) (i32.const 256)))
    (if (i32.ne (i32.load8_u (i32.const 272)) (i32.const 6)) (then unreachable))
    (i32.store8 (i32.const 136) (i32.const 1))
    (i32.store (i32.const 144) (local.get $client))
    (call $ok (call $poll (i32.const 128) (i32.const 192) (i32.const 1) (i32.const 224)))
    (if (i32.ne (i32.load (i32.const 224)) (i32.const 1)) (then unreachable))
    (if (i32.load16_u (i32.const 200)) (then unreachable))

    ;; Read two iovecs contiguously, first peeking and then consuming.
    (i32.store (i32.const 16) (i32.const 32))
    (i32.store (i32.const 20) (i32.const 2))
    (i32.store (i32.const 24) (i32.const 34))
    (i32.store (i32.const 28) (i32.const 2))
    (call $ok (call $receive (local.get $client) (i32.const 16) (i32.const 2)
      (i32.const 3) (i32.const 4) (i32.const 8)))
    (call $check-message)
    (i32.store (i32.const 32) (i32.const 0))
    (call $ok (call $receive (local.get $client) (i32.const 16) (i32.const 2)
      (i32.const 2) (i32.const 4) (i32.const 8)))
    (call $check-message)

    (i32.store (i32.const 16) (i32.const 64))
    (i32.store (i32.const 24) (i32.const 66))
    (call $ok (call $send (local.get $client) (i32.const 16) (i32.const 2)
      (i32.const 0) (i32.const 4)))
    (if (i32.ne (i32.load (i32.const 4)) (i32.const 4)) (then unreachable))
    (call $ok (call $shutdown (local.get $client) (i32.const 2)))
    (call $ok (call $close (local.get $client))))
)
