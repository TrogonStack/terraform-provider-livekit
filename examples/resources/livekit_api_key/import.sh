# The secret is not importable: the API returns it only when the key is
# generated, so an imported key has a null secret.
terraform import livekit_api_key.backend p_xxxxxxxxxxxx/APIxxxxxxxxxxxx
