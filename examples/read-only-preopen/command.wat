(component
  (import "wasi:filesystem/types@0.3.2" (instance $types
    (export "descriptor" (type $descriptor (sub resource)))
    (type $code (variant
      (case "access") (case "already") (case "bad-descriptor") (case "busy") (case "deadlock")
      (case "quota") (case "exist") (case "file-too-large") (case "illegal-byte-sequence") (case "in-progress")
      (case "interrupted") (case "invalid") (case "io") (case "is-directory") (case "loop")
      (case "too-many-links") (case "message-size") (case "name-too-long") (case "no-device") (case "no-entry")
      (case "no-lock") (case "insufficient-memory") (case "insufficient-space") (case "not-directory") (case "not-empty")
      (case "not-recoverable") (case "unsupported") (case "no-tty") (case "no-such-device") (case "overflow")
      (case "not-permitted") (case "pipe") (case "read-only") (case "invalid-seek") (case "text-file-busy")
      (case "cross-device")
      (case "other" (option string))))
    (export "error-code" (type $error (eq $code)))
    (type $path-flags (flags "symlink-follow"))
    (export "path-flags" (type $path (eq $path-flags)))
    (type $open-flags (flags "create" "directory" "exclusive" "truncate"))
    (export "open-flags" (type $open (eq $open-flags)))
    (type $descriptor-flags (flags "read" "write" "file-integrity-sync" "data-integrity-sync" "requested-write-sync" "mutate-directory"))
    (export "descriptor-flags" (type $flags (eq $descriptor-flags)))
    (type $opened (result (own $descriptor) (error $error)))
    (export "[method]descriptor.open-at" (func async
      (param "self" (borrow $descriptor)) (param "path-flags" $path)
      (param "path" string) (param "open-flags" $open) (param "flags" $flags)
      (result $opened)))
  ))
  (alias export $types "descriptor" (type $descriptor))
  (import "wasi:filesystem/preopens@0.3.2" (instance $preopens
    (export "descriptor" (type $preopen-descriptor (eq $descriptor)))
    (type $preopen (tuple (own $preopen-descriptor) string))
    (export "get-directories" (func (result (list $preopen))))
  ))

  (core module $memory
    (memory (export "memory") 1)
    ;; The example uses one instance per run. The bump allocator serves
    ;; fresh allocations for the preopen list, mount names, and error values.
    (global $next (mut i32) (i32.const 64))
    (func (export "realloc") (param i32 i32) (param $align i32) (param $len i32) (result i32)
      (local $ptr i32)
      (local.set $ptr (i32.and
        (i32.add (global.get $next) (i32.sub (local.get $align) (i32.const 1)))
        (i32.sub (i32.const 0) (local.get $align))))
      (global.set $next (i32.add (local.get $ptr) (local.get $len)))
      (local.get $ptr)))
  (core instance $memory (instantiate $memory))
  (alias core export $memory "memory" (core memory $mem))
  (alias core export $memory "realloc" (core func $realloc))

  (core func $get-directories (canon lower (func $preopens "get-directories")
    (memory $mem) (realloc $realloc)))
  (core func $open-at (canon lower (func $types "[method]descriptor.open-at")
    (memory $mem) (realloc $realloc)))
  (core func $drop-descriptor (canon resource.drop $descriptor))

  (core module $body
    (import "" "memory" (memory 1))
    (import "" "get-directories" (func $get-directories (param i32)))
    (import "" "open-at" (func $open-at (param i32 i32 i32 i32 i32 i32 i32)))
    (import "" "drop-descriptor" (func $drop-descriptor (param i32)))
    (data (i32.const 32) "message.txt")

    ;; With no create or truncate flags, even a successful write-only open
    ;; will leave the file unchanged. Bit 0 requests read; bit 1 requests write.
    (func $open (param $dir i32) (param $rights i32) (result i32)
      (call $open-at (local.get $dir) (i32.const 0) (i32.const 32) (i32.const 11)
        (i32.const 0) (local.get $rights) (i32.const 8))
      (i32.load8_u (i32.const 8)))

    (func (export "run") (result i32)
      (local $dir i32)
      ;; get-directories writes a pointer and a length at addresses 0 and 4.
      (call $get-directories (i32.const 0))
      (if (i32.ne (i32.load (i32.const 4)) (i32.const 1))
        (then (return (i32.const 1))))
      ;; The first tuple starts with the owned directory descriptor.
      (local.set $dir (i32.load (i32.load (i32.const 0))))
      (if (call $open (local.get $dir) (i32.const 1))
        (then (call $drop-descriptor (local.get $dir)) (return (i32.const 1))))
      ;; An open-at result has its discriminant at 8 and its payload at 12.
      (call $drop-descriptor (i32.load (i32.const 12)))
      (if (i32.eqz (call $open (local.get $dir) (i32.const 2)))
        (then
          (call $drop-descriptor (i32.load (i32.const 12)))
          (call $drop-descriptor (local.get $dir))
          (return (i32.const 1))))
      (call $drop-descriptor (local.get $dir))
      (i32.const 0)))

  (core instance $guest (instantiate $body (with "" (instance
    (export "memory" (memory $mem))
    (export "get-directories" (func $get-directories))
    (export "open-at" (func $open-at))
    (export "drop-descriptor" (func $drop-descriptor))))))
  (func $run async (result (result)) (canon lift (core func $guest "run")))
  (instance $command (export "run" (func $run)))
  (export "wasi:cli/run@0.3.2" (instance $command)))
