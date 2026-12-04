(component
  (import "wasi:clocks/monotonic-clock@0.2.0" (instance $clock
    (export "resolution" (func (result u64)))))
  (import "app" (instance $app
    (export "report-resolution" (func (param "nanoseconds" u64)))))

  (core func $resolution (canon lower (func $clock "resolution")))
  (core func $report (canon lower (func $app "report-resolution")))
  (core module $body
    (import "host" "resolution" (func $resolution (result i64)))
    (import "host" "report-resolution" (func $report (param i64)))
    (func (export "report-clock") (result i64)
      (local $nanoseconds i64)
      (local.set $nanoseconds (call $resolution))
      (call $report (local.get $nanoseconds))
      (local.get $nanoseconds)))
  (core instance $guest (instantiate $body (with "host" (instance
    (export "resolution" (func $resolution))
    (export "report-resolution" (func $report))))))
  (func (export "report-clock") (result u64)
    (canon lift (core func $guest "report-clock"))))
