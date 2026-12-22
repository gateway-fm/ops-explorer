-- The RFC 9964 signature is larger. Keep the existing session shape and
-- bound ciphertext to the 20 KiB access-token limit plus the AEAD overhead.
ALTER TABLE explorer_sso_v2.contexts
    DROP CONSTRAINT contexts_check3,
    ADD CONSTRAINT contexts_check3 CHECK ((active_auth_hash IS NULL AND activation IS NULL AND activated_at IS NULL AND token_key_id IS NULL AND token_cipher IS NULL AND original_token_expiry IS NULL) OR
        (active_auth_hash IS NOT NULL AND octet_length(active_auth_hash)=32 AND activation IS NOT NULL AND
         activation<>'00000000-0000-0000-0000-000000000000' AND activated_at IS NOT NULL AND activated_at BETWEEN 0 AND last_change AND
         token_key_id IS NOT NULL AND token_key_id ~ '^[a-z][a-z0-9_-]{0,31}$' AND token_cipher IS NOT NULL AND octet_length(token_cipher) BETWEEN 29 AND 20508 AND
         original_token_expiry IS NOT NULL AND original_token_expiry>activated_at AND original_token_expiry<=activated_at+330 AND original_token_expiry<=retain_until));

---- create above / drop below ----

ALTER TABLE explorer_sso_v2.contexts
    DROP CONSTRAINT contexts_check3,
    ADD CONSTRAINT contexts_check3 CHECK ((active_auth_hash IS NULL AND activation IS NULL AND activated_at IS NULL AND token_key_id IS NULL AND token_cipher IS NULL AND original_token_expiry IS NULL) OR
        (active_auth_hash IS NOT NULL AND octet_length(active_auth_hash)=32 AND activation IS NOT NULL AND
         activation<>'00000000-0000-0000-0000-000000000000' AND activated_at IS NOT NULL AND activated_at BETWEEN 0 AND last_change AND
         token_key_id IS NOT NULL AND token_key_id ~ '^[a-z][a-z0-9_-]{0,31}$' AND token_cipher IS NOT NULL AND octet_length(token_cipher) BETWEEN 29 AND 16412 AND
         original_token_expiry IS NOT NULL AND original_token_expiry>activated_at AND original_token_expiry<=activated_at+330 AND original_token_expiry<=retain_until));
