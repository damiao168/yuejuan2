use super::*;
use std::{sync::mpsc, thread, time::Duration};

const SERVER: &str = "https://scan.example.test/api";
const TENANT: &str = "ca119697-a5a9-4f3c-af86-631dfb016f80";

#[test]
fn offline_expiry_cannot_be_extended_by_wall_clock_rollback() {
    let expiry = Utc::now() + chrono::Duration::minutes(5);
    let lease = OfflineLease::new(expiry);
    assert!(!lease.is_expired_at(expiry - chrono::Duration::seconds(1), Instant::now()));
    assert!(lease.is_expired_at(expiry - chrono::Duration::days(1), lease.deadline));

    let lease = OfflineLease::new(expiry);
    assert!(lease.is_expired_at(expiry, Instant::now()));
    assert!(lease.is_expired_at(expiry - chrono::Duration::days(1), Instant::now()));
}

#[test]
fn stale_logout_preserves_current_binding_and_failed_cleanup_can_retry() {
    let _test = SESSION_TEST_LOCK.lock().unwrap();
    let actor = uuid::Uuid::new_v4().to_string();
    let scope = scope_path_component(SERVER, TENANT, &actor).unwrap();
    let stale = bind_scope(SERVER, TENANT, &actor).unwrap();
    let expires = Utc::now() - chrono::Duration::seconds(1);
    let active = bind_scope_with_expiry(SERVER, TENANT, &actor, Some(expires)).unwrap();
    assert!(clear_scope_with_cleanup(Some(&stale), &scope, || panic!("stale cleanup")).is_err());
    assert!(clear_scope_with_cleanup(Some(&active), "other", || panic!("wrong scope")).is_err());
    assert!(with_session::<()>(&active, || panic!("expired session")).is_err());

    let failed = clear_scope_with_cleanup(Some(&active), &scope, || Err("failed".into()));
    assert_eq!(failed.unwrap_err(), "failed");
    assert!(with_session::<()>(&active, || panic!("cleared session")).is_err());
    clear_scope_with_cleanup(None, &scope, || Ok(())).unwrap();
}

#[test]
fn ordinary_operations_overlap_and_exclusive_work_waits() {
    let _test = SESSION_TEST_LOCK.lock().unwrap();
    let actor = uuid::Uuid::new_v4().to_string();
    let lease = bind_scope(SERVER, TENANT, &actor).unwrap();
    let (admitted_tx, admitted_rx) = mpsc::channel();
    let (finish_tx, finish_rx) = mpsc::channel();
    let reading_lease = lease.clone();
    let in_flight = thread::spawn(move || {
        with_session(&reading_lease, || {
            admitted_tx.send(()).unwrap();
            finish_rx.recv_timeout(Duration::from_secs(5)).unwrap();
            Ok(())
        })
    });
    admitted_rx.recv_timeout(Duration::from_secs(5)).unwrap();
    assert!(OPERATION_LOCK.try_read().is_ok());
    assert!(OPERATION_LOCK.try_write().is_err());
    with_session(&lease, || Ok(())).unwrap();

    let clear = thread::spawn(clear_scope);
    finish_tx.send(()).unwrap();
    in_flight.join().unwrap().unwrap();
    clear.join().unwrap().unwrap();
    assert!(with_session::<()>(&lease, || panic!("cleared session")).is_err());
}

#[cfg(windows)]
#[test]
fn bound_scope_reuses_native_key_and_database_then_reopens_retained_data() {
    use super::super::crypto::{
        decrypt_json, durable_credential_account, encrypt_json, DURABLE_CREDENTIAL_SERVICE,
    };
    use zeroize::Zeroizing;

    struct IsolatedAccount(PathBuf, keyring::Entry);
    impl Drop for IsolatedAccount {
        fn drop(&mut self) {
            let _ = clear_scope();
            let _ = self.1.delete_credential();
            let _ = fs::remove_dir_all(&self.0);
        }
    }

    let _test = SESSION_TEST_LOCK.lock().unwrap();
    let data =
        std::env::temp_dir().join(format!("edugrade-session-cache-{}", uuid::Uuid::new_v4()));
    let actor = uuid::Uuid::new_v4().to_string();
    let scope = scope_path_component(SERVER, TENANT, &actor).unwrap();
    let account = durable_credential_account(&account_root(&data, &scope)).unwrap();
    let entry = keyring::Entry::new(DURABLE_CREDENTIAL_SERVICE, &account).unwrap();
    let fixture = IsolatedAccount(data, entry);
    let lease = bind_scope(SERVER, TENANT, &actor).unwrap();
    assert!(
        !fixture.0.exists(),
        "binding alone must not open the account"
    );
    let payload = serde_json::json!({"synthetic": 19});
    let cached_store = with_session(&lease, || {
        with_store_at(&fixture.0, |store| {
            let conn = store.database()?;
            conn.execute_batch(
                "CREATE TEMP TABLE session_marker(value); INSERT INTO session_marker VALUES(1)",
            )
            .map_err(super::super::connection::sql_error)?;
            let (ciphertext, nonce) = encrypt_json(&store.key, &payload)?;
            conn.execute(
                "INSERT INTO draft VALUES('synthetic','A','now','later','draft',NULL,?1,?2,'now')",
                [&ciphertext, &nonce],
            )
            .map_err(super::super::connection::sql_error)?;
            with_active_scope(|scope| {
                let cache = scope.cache.lock().unwrap();
                Ok(Arc::downgrade(cache.store.as_ref().unwrap()))
            })
        })
    })
    .unwrap();

    // 直接移除合成账号的原生条目。若热路径还访问凭据或重开数据库，下一次调用便会失败。
    let encoded = Zeroizing::new(fixture.1.get_password().unwrap());
    fixture.1.delete_credential().unwrap();
    with_session(&lease, || {
        with_store_at(&fixture.0, |store| {
            let result: (i64, String, i64) = store.database()?.query_row(
                "SELECT (SELECT value FROM session_marker), (SELECT journal_mode FROM pragma_journal_mode), (SELECT timeout FROM pragma_busy_timeout)",
                [], |row| Ok((row.get(0)?, row.get(1)?, row.get(2)?)),
            ).map_err(super::super::connection::sql_error)?;
            assert_eq!(result, (1, "wal".into(), 15_000));
            Ok(())
        })
    }).unwrap();
    let competing_lease = open_account_lease(&fixture.0, &scope).unwrap();
    assert!(matches!(
        competing_lease.try_lock(),
        Err(fs::TryLockError::WouldBlock)
    ));
    clear_scope().unwrap();
    assert!(cached_store.upgrade().is_none());
    competing_lease.try_lock().unwrap();
    competing_lease.unlock().unwrap();
    assert!(with_session::<()>(&lease, || panic!("old lease")).is_err());

    let next = bind_scope(SERVER, TENANT, &actor).unwrap();
    let error = with_session(&next, || with_store_at(&fixture.0, |_| Ok(()))).unwrap_err();
    assert!(error.contains("master key is missing"), "{error}");
    fixture.1.set_password(&encoded).unwrap();
    with_session(&next, || {
        with_store_at(&fixture.0, |store| {
            let conn = store.database()?;
            assert!(conn
                .query_row("SELECT value FROM session_marker", [], |_| Ok(()))
                .is_err());
            let (ciphertext, nonce): (String, String) = conn
                .query_row(
                    "SELECT payload_ciphertext,payload_nonce FROM draft WHERE task_id='synthetic'",
                    [],
                    |row| Ok((row.get(0)?, row.get(1)?)),
                )
                .map_err(super::super::connection::sql_error)?;
            assert_eq!(
                decrypt_json::<serde_json::Value>(&store.key, &ciphertext, &nonce)?,
                payload
            );
            Ok(())
        })
    })
    .unwrap();
}
