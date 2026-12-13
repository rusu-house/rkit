// Execute the submitted Go function without WASI filesystem, network,
// process or environment access. Only the test transcript crosses back.
'use strict';
const fs = require('node:fs');
function rejectGuest() {
    fs.writeSync(2, 'guest rejected\n');
    process.exit(42);
}
const mod = new WebAssembly.Module(fs.readFileSync(process.argv[2]));
let instance, length = 0;
const view = () => new DataView(instance.exports.memory.buffer);
const host = {
    sched_yield: () => 0,
    proc_exit: code => code === 0 ? process.exit(0) : rejectGuest(),
    args_sizes_get: zero,
    args_get: () => 0,
    environ_sizes_get: zero,
    environ_get: () => 0,
    clock_time_get: (id, precision, out) => {
        view().setBigUint64(out, process.hrtime.bigint(), true);
        return 0;
    },
    random_get: (addr, n) => {
        new Uint8Array(view().buffer, addr, n).fill(42);
        return 0;
    },
    fd_write: (fd, ptr, n, written) => {
        if (fd !== 1 && fd !== 2) return 8;
        const v = view();
        let total = 0;
        for (let i = 0; i < n; i++) {
            const addr = v.getUint32(ptr + i * 8, true);
            const size = v.getUint32(ptr + i * 8 + 4, true);
            if ((length += size) > 65536) rejectGuest();
            if (fd === 1) fs.writeSync(1, new Uint8Array(v.buffer, addr, size));
            total += size;
        }
        v.setUint32(written, total, true);
        return 0;
    }
};
function zero(a, b) {
    view().setUint32(a, 0, true);
    view().setUint32(b, 0, true);
    return 0;
}
for (const imp of WebAssembly.Module.imports(mod)) {
    if (imp.module !== 'wasi_snapshot_preview1' || imp.kind !== 'function') rejectGuest();
    if (!Object.hasOwn(host, imp.name)) host[imp.name] = () => 8;
}
instance = new WebAssembly.Instance(mod, {wasi_snapshot_preview1: host});
try {
    instance.exports._start();
} catch (err) {
    if (err instanceof WebAssembly.RuntimeError) rejectGuest();
    throw err;
}
