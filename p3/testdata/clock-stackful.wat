(component
  (import "wasi:clocks/monotonic-clock@0.3.2" (instance $clock
    (export "wait-for" (func async (param "how-long" u64)))
  ))
  (type $status (result))
  (type $command (func async (result $status)))
  (core func $wait (canon lower (func $clock "wait-for")))
  (core module $m
    (import "" "wait" (func $wait (param i64)))
    (func (export "run") (result i32)
      (call $wait (i64.const 1000000))
      (i32.const 0)
    )
  )
  (core instance $guest (instantiate $m (with "" (instance
    (export "wait" (func $wait))
  ))))
  (func $run (type $command)
    (canon lift (core func $guest "run")))
  (instance $run-interface (export "run" (func $run)))
  (export "wasi:cli/run@0.3.2" (instance $run-interface))
)
