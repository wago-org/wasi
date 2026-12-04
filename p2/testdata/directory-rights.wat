(component
  (import "wasi:filesystem/types@0.2.0" (instance $types
    (export "descriptor" (type $descriptor (sub resource)))
    (type $path-flags-type (flags "symlink-follow"))
    (export "path-flags" (type $path-flags (eq $path-flags-type)))
    (type $open-flags-type (flags "create" "directory" "exclusive" "truncate"))
    (export "open-flags" (type $open-flags (eq $open-flags-type)))
    (type $descriptor-flags-type (flags "read" "write" "file-integrity-sync"
      "data-integrity-sync" "requested-write-sync" "mutate-directory"))
    (export "descriptor-flags" (type $descriptor-flags (eq $descriptor-flags-type)))
    (type $error-type (enum
      "access" "would-block" "already" "bad-descriptor" "busy" "deadlock"
      "quota" "exist" "file-too-large" "illegal-byte-sequence" "in-progress"
      "interrupted" "invalid" "io" "is-directory" "loop" "too-many-links"
      "message-size" "name-too-long" "no-device" "no-entry" "no-lock"
      "insufficient-memory" "insufficient-space" "not-directory" "not-empty"
      "not-recoverable" "unsupported" "no-tty" "no-such-device" "overflow"
      "not-permitted" "pipe" "read-only" "invalid-seek" "text-file-busy" "cross-device"))
    (export "error-code" (type $error (eq $error-type)))
    (export "[method]descriptor.open-at" (func
      (param "self" (borrow $descriptor))
      (param "path-flags" $path-flags)
      (param "path" string)
      (param "open-flags" $open-flags)
      (param "flags" $descriptor-flags)
      (result (result (own $descriptor) (error $error)))))
    (export "[method]descriptor.create-directory-at" (func
      (param "self" (borrow $descriptor))
      (param "path" string)
      (result (result (error $error)))))))
  (alias export $types "descriptor" (type $descriptor))
  (import "wasi:filesystem/preopens@0.2.0" (instance $preopens
    (alias outer 1 $descriptor (type $descriptor-type))
    (export "descriptor" (type $descriptor (eq $descriptor-type)))
    (export "get-directories" (func (result (list (tuple (own $descriptor) string)))))))
  (core module $storage
    (memory (export "memory") 1)
    (data (i32.const 32) ".created")
    (global $next (mut i32) (i32.const 64))
    (func (export "realloc") (param i32 i32 i32 i32) (result i32)
      (local $start i32)
      (local.set $start (i32.and
        (i32.add (global.get $next) (i32.sub (local.get 2) (i32.const 1)))
        (i32.sub (i32.const 0) (local.get 2))))
      (global.set $next (i32.add (local.get $start) (local.get 3)))
      (local.get $start)))
  (core instance $storage (instantiate $storage))
  (alias core export $storage "memory" (core memory $memory))
  (alias core export $storage "realloc" (core func $realloc))
  (core func $get (canon lower (func $preopens "get-directories") (memory $memory) (realloc $realloc)))
  (core func $open (canon lower (func $types "[method]descriptor.open-at") (memory $memory)))
  (core func $mkdir (canon lower (func $types "[method]descriptor.create-directory-at") (memory $memory)))
  (core func $drop (canon resource.drop $descriptor))
  (core module $guest
    (import "host" "memory" (memory 1))
    (import "host" "get" (func $get (param i32)))
    (import "host" "open" (func $open (param i32 i32 i32 i32 i32 i32 i32)))
    (import "host" "mkdir" (func $mkdir (param i32 i32 i32 i32)))
    (import "host" "drop" (func $drop (param i32)))
    ;; Zero means success. The error discriminant is offset by 100 for the
    ;; directory reopen, 200 for create-directory-at, or 300 for file creation.
    (func $probe (param $flags i32) (param $file i32) (result i32)
      (local $preopen i32) (local $dir i32)
      (call $get (i32.const 0))
      (if (i32.ne (i32.load (i32.const 4)) (i32.const 1))
        (then (return (i32.const 1))))
      (local.set $preopen (i32.load (i32.load (i32.const 0))))
      ;; Reopen "." with the caller's flags and an explicit directory requirement.
      (call $open (local.get $preopen) (i32.const 0) (i32.const 32) (i32.const 1)
        (i32.const 2) (local.get $flags) (i32.const 8))
      (call $drop (local.get $preopen))
      (if (i32.load8_u (i32.const 8))
        (then (return (i32.add (i32.const 100) (i32.load8_u (i32.const 12))))))
      (local.set $dir (i32.load (i32.const 12)))
      (if (local.get $file)
        (then
          (call $open (local.get $dir) (i32.const 0) (i32.const 33) (i32.const 7)
            (i32.const 1) (i32.const 2) (i32.const 8))
          (call $drop (local.get $dir))
          (if (i32.load8_u (i32.const 8))
            (then (return (i32.add (i32.const 300) (i32.load8_u (i32.const 12))))))
          (call $drop (i32.load (i32.const 12)))
          (return (i32.const 0))))
      (call $mkdir (local.get $dir) (i32.const 33) (i32.const 7) (i32.const 16))
      (call $drop (local.get $dir))
      (if (i32.load8_u (i32.const 16))
        (then (return (i32.add (i32.const 200) (i32.load8_u (i32.const 17))))))
      (i32.const 0))
    (func (export "probe") (param i32) (result i32)
      (call $probe (local.get 0) (i32.const 0)))
    (func (export "probe-file") (param i32) (result i32)
      (call $probe (local.get 0) (i32.const 1))))
  (core instance $guest (instantiate $guest (with "host" (instance
    (export "memory" (memory $memory))
    (export "get" (func $get))
    (export "open" (func $open))
    (export "mkdir" (func $mkdir))
    (export "drop" (func $drop))))))
  (func (export "probe") (param "flags" u32) (result u32)
    (canon lift (core func $guest "probe")))
  (func (export "probe-file") (param "flags" u32) (result u32)
    (canon lift (core func $guest "probe-file"))))
