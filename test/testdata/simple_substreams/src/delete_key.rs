// Fixtures for the `state.delete_key` and `state.delete_keys` host functions.
// They call the host functions directly: the substreams crate this fixture
// builds against predates them.

use substreams::errors::Error;
use substreams::store::{StoreGet, StoreGetInt64, StoreNew, StoreSet, StoreSetInt64};

use crate::pb::test;

mod state {
    #[link(wasm_import_module = "state")]
    unsafe extern "C" {
        pub fn delete_key(ord: i64, key_ptr: *const u8, key_len: u32);
        pub fn delete_keys(ord: i64, keys_ptr: *const u8, keys_len: u32);
    }
}

fn delete_key(ord: u64, key: &str) {
    unsafe { state::delete_key(ord as i64, key.as_ptr(), key.len() as u32) }
}

fn delete_keys(ord: u64, keys: &[String]) {
    let mut payload = Vec::new();
    for key in keys {
        payload.extend_from_slice(&(key.len() as u32).to_le_bytes());
        payload.extend_from_slice(key.as_bytes());
    }
    unsafe { state::delete_keys(ord as i64, payload.as_ptr(), payload.len() as u32) }
}

// Block N holds `key:N`, every `key:M:child` (M <= N), `batch:N:a`,
// `batch:N:b`, `revive` = N and `once` = 5 (from block 5 on).
fn store_delete_key(block: test::Block, s: StoreSetInt64) {
    let n = block.number;
    let value = n as i64;

    s.set(1, format!("key:{n}"), &value);
    s.set(1, format!("key:{n}:child"), &value);
    s.set(1, format!("batch:{n}:a"), &value);
    s.set(1, format!("batch:{n}:b"), &value);

    if n > 1 {
        let previous = n - 1;
        // Exact: `key:{previous}:child` survives.
        delete_key(2, &format!("key:{previous}"));
        delete_keys(2, &[format!("batch:{previous}:a"), format!("batch:{previous}:b")]);
    }

    // Set then delete in the same block.
    s.set(3, format!("tmp:{n}"), &value);
    delete_key(4, &format!("tmp:{n}"));

    // Delete then set in the same block.
    delete_key(5, "revive");
    s.set(6, "revive", &value);

    // Delete then set once, never touched again: the squash of the partial
    // holding block 5 must delete it before merging the segment's value, and
    // later partials must not delete it.
    if n == 5 {
        delete_key(7, "once");
        s.set(8, "once", &value);
    }

    // Absent keys, and an empty batch.
    delete_key(9, "absent");
    delete_keys(9, &["absent:a".to_string(), "absent:b".to_string()]);
    delete_keys(9, &[]);
}

fn assert_store_delete_key(block: test::Block, s: StoreGetInt64) -> Result<test::Boolean, Error> {
    let n = block.number;
    let value = n as i64;

    assert_eq!(Some(value), s.get_last(format!("key:{n}")));
    assert_eq!(Some(value), s.get_last(format!("key:{n}:child")));
    assert_eq!(Some(value), s.get_last(format!("batch:{n}:a")));
    assert_eq!(Some(value), s.get_last(format!("batch:{n}:b")));
    if n > 1 {
        let previous = n - 1;
        assert_eq!(None, s.get_last(format!("key:{previous}")));
        assert_eq!(Some(previous as i64), s.get_last(format!("key:{previous}:child")));
        assert_eq!(None, s.get_last(format!("batch:{previous}:a")));
        assert_eq!(None, s.get_last(format!("batch:{previous}:b")));
    }
    assert_eq!(None, s.get_last(format!("tmp:{n}")));
    assert_eq!(Some(value), s.get_last("revive"));
    assert_eq!(if n >= 5 { Some(5) } else { None }, s.get_last("once"));

    Ok(test::Boolean { result: true })
}

#[unsafe(no_mangle)]
pub extern "C" fn test_store_delete_key(block_ptr: *mut u8, block_len: usize) {
    substreams::register_panic_hook();
    let block: test::Block = substreams::proto::decode_ptr(block_ptr, block_len).unwrap();
    store_delete_key(block, StoreSetInt64::new())
}

#[unsafe(no_mangle)]
pub extern "C" fn assert_test_store_delete_key(block_ptr: *mut u8, block_len: usize, store_ptr: u32) {
    substreams::register_panic_hook();
    let block: test::Block = substreams::proto::decode_ptr(block_ptr, block_len).unwrap();
    let result = assert_store_delete_key(block, StoreGetInt64::new(store_ptr));
    substreams::output(result.unwrap());
}
