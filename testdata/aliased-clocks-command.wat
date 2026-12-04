(component
  (type $clock-type (instance
    (export "get-resolution" (func (result u64)))))
  (import "default-clock" (implements "wasi:clocks/monotonic-clock@0.3.2")
    (instance $default (type $clock-type)))
  (import "custom-clock" (implements "wasi:clocks/monotonic-clock@0.3.2")
    (instance $custom (type $clock-type)))

  (core func $default-resolution (canon lower (func $default "get-resolution")))
  (core func $custom-resolution (canon lower (func $custom "get-resolution")))
  (core module $body
    (import "host" "default-resolution" (func $default (result i64)))
    (import "host" "custom-resolution" (func $custom (result i64)))
    (func (export "run") (result i32)
      (i32.or (i64.ne (call $default) (i64.const 1))
              (i64.ne (call $custom) (i64.const 250)))))
  (core instance $body (instantiate $body (with "host" (instance
    (export "default-resolution" (func $default-resolution))
    (export "custom-resolution" (func $custom-resolution))))))
  (func $run async (result (result)) (canon lift (core func $body "run")))
  (instance $command (export "run" (func $run)))
  (export "clock-check" (implements "wasi:cli/run@0.3.2") (instance $command)))
