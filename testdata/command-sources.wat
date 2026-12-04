(component
  (type $instant (record (field "seconds" s64) (field "nanoseconds" u32)))
  (import "wasi:clocks/system-clock@0.3.2" (instance $clock
    (export "instant" (type $time (eq $instant)))
    (export "now" (func (result $time)))))
  (import "wasi:random/random@0.3.2" (instance $random
    (export "get-random-u64" (func (result u64)))))
  (core module $memory (memory (export "memory") 1))
  (core instance $memory (instantiate $memory))
  (core func $now (canon lower (func $clock "now") (memory (core memory $memory "memory"))))
  (core func $random (canon lower (func $random "get-random-u64")))

  (core module $body
    (import "" "memory" (memory 1))
    (import "" "now" (func $now (param i32)))
    (import "" "random" (func $random (result i64)))
    (func (export "run") (result i32)
      (call $now (i32.const 0))
      (if (i64.ne (i64.load (i32.const 0)) (i64.const 123)) (then unreachable))
      (if (i32.ne (i32.load (i32.const 8)) (i32.const 456)) (then unreachable))
      (if (i64.ne (call $random) (i64.const 0x0807060504030201)) (then unreachable))
      (i32.const 0)))
  (core instance $core (instantiate $body (with "" (instance
    (export "memory" (memory $memory "memory"))
    (export "now" (func $now))
    (export "random" (func $random))))))
  (func $run async (result (result)) (canon lift (core func $core "run")))
  (instance $run (export "run" (func $run)))
  (export "wasi:cli/run@0.3.2" (instance $run)))
