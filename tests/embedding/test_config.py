"""Settings parsing: defaults, overrides and rejected values."""

from __future__ import annotations

import pytest

from feedstock_embedding.config import Settings


def test_defaults_match_contract():
    settings = Settings.from_env({})

    assert settings.host == "0.0.0.0"
    assert settings.port == 8080
    assert settings.backend == "fastembed"
    assert settings.model == "BAAI/bge-small-zh-v1.5"
    assert settings.model_id == "BAAI/bge-small-zh-v1.5"
    assert settings.model_version == "bge-small-zh-v1.5-1"
    assert settings.cache_dir == "/models/fastembed"
    assert settings.max_batch == 64
    assert settings.max_text_len == 4096
    assert settings.max_body_bytes == 4 * 1024 * 1024


def test_cache_dir_defaults_to_hf_home_fastembed():
    settings = Settings.from_env({"HF_HOME": "/cache/hf"})
    assert settings.cache_dir == "/cache/hf/fastembed"


def test_all_environment_overrides_are_applied():
    settings = Settings.from_env(
        {
            "EMBEDDING_HOST": "127.0.0.1",
            "EMBEDDING_PORT": "18080",
            "EMBEDDING_BACKEND": "fastembed",
            "EMBEDDING_MODEL": "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2",
            "EMBEDDING_MODEL_ID": "custom-model",
            "EMBEDDING_MODEL_VERSION": "custom-v2",
            "EMBEDDING_CACHE_DIR": "/custom/cache",
            "EMBEDDING_MAX_BATCH": "8",
            "EMBEDDING_MAX_TEXT_LEN": "128",
            "EMBEDDING_MAX_BODY_BYTES": "1024",
            "EMBEDDING_LOG_LEVEL": "debug",
        }
    )

    assert settings.host == "127.0.0.1"
    assert settings.port == 18080
    assert settings.model == "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2"
    assert settings.model_id == "custom-model"
    assert settings.model_version == "custom-v2"
    assert settings.cache_dir == "/custom/cache"
    assert settings.max_batch == 8
    assert settings.max_text_len == 128
    assert settings.max_body_bytes == 1024
    assert settings.log_level == "DEBUG"


def test_model_id_and_version_derive_from_model_when_not_set():
    settings = Settings.from_env(
        {"EMBEDDING_MODEL": "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2"}
    )
    assert settings.model_id == "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2"
    assert settings.model_version == "paraphrase-multilingual-MiniLM-L12-v2-1"


def test_deterministic_backend_has_its_own_model_identity():
    settings = Settings.from_env({"EMBEDDING_BACKEND": "deterministic"})
    assert settings.backend == "deterministic"
    assert settings.model_id == "deterministic/hash-v1"
    assert settings.model_version == "deterministic-hash-v1"

    overridden = Settings.from_env(
        {
            "EMBEDDING_BACKEND": "deterministic",
            "EMBEDDING_MODEL_ID": "test-model",
            "EMBEDDING_MODEL_VERSION": "test-v1",
        }
    )
    assert overridden.model_id == "test-model"
    assert overridden.model_version == "test-v1"


@pytest.mark.parametrize(
    "env,expected_error",
    [
        ({"EMBEDDING_BACKEND": "other"}, "EMBEDDING_BACKEND"),
        ({"EMBEDDING_PORT": "0"}, "EMBEDDING_PORT"),
        ({"EMBEDDING_PORT": "70000"}, "EMBEDDING_PORT"),
        ({"EMBEDDING_PORT": "abc"}, "EMBEDDING_PORT"),
        ({"EMBEDDING_MAX_BATCH": "0"}, "EMBEDDING_MAX_BATCH"),
        ({"EMBEDDING_MAX_BATCH": "65"}, "EMBEDDING_MAX_BATCH"),
        ({"EMBEDDING_MAX_TEXT_LEN": "0"}, "EMBEDDING_MAX_TEXT_LEN"),
        ({"EMBEDDING_MAX_TEXT_LEN": "4097"}, "EMBEDDING_MAX_TEXT_LEN"),
        ({"EMBEDDING_MAX_BODY_BYTES": "0"}, "EMBEDDING_MAX_BODY_BYTES"),
        ({"EMBEDDING_LOG_LEVEL": "LOUD"}, "EMBEDDING_LOG_LEVEL"),
        ({"EMBEDDING_HOST": " "}, "EMBEDDING_HOST"),
    ],
)
def test_invalid_environment_values_are_rejected(env, expected_error):
    with pytest.raises(ValueError, match=expected_error):
        Settings.from_env(env)
