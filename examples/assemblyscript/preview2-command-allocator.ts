// Re-export this function from a Preview 1 command before adapting it to
// Preview 2. The command adapter requests fresh storage for its stack and state.
export function cabi_realloc(oldPtr: usize, oldSize: usize, align: usize, newSize: usize): usize {
  if (oldPtr != 0 || oldSize != 0 || newSize == 0) unreachable();
  if (align == 0 || (align & (align - 1)) != 0) unreachable();

  const ptr = __alloc(newSize);
  if ((ptr & (align - 1)) != 0) unreachable();
  return ptr;
}
