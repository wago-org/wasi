(component
  (type $timezone-type (instance
    (type $datetime (record (field "seconds" u64) (field "nanoseconds" u32)))
    (export "datetime" (type $dt (eq $datetime)))
    (export "utc-offset" (func (param "when" $dt) (result s32)))))
  (import "wasi:clocks/timezone@0.2" (versionsuffix ".12") (instance $timezone (type $timezone-type)))
  (alias export $timezone "utc-offset" (func $offset))
  (core func $offset-core (canon lower (func $offset)))
  (core instance $env (export "offset" (func $offset-core)))
  (core module $m
    (import "env" "offset" (func $offset (param i64 i32) (result i32)))
    (func (export "offset") (param i64 i32) (result i32)
      local.get 0 local.get 1 call $offset))
  (core instance $core (instantiate $m (with "env" (instance $env))))
  (func (export "offset") (param "seconds" u64) (param "nanoseconds" u32) (result s32)
    (canon lift (core func $core "offset"))))
