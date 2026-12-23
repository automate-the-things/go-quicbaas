### Security

- Logging out everywhere over REST (`DELETE /api/v1/iam/sessions`) now revokes the caller's access and refresh credentials in its tenant, and refuses when it cannot, instead of deleting only session records (#1657). Credentials issued before this change record no owner, so logging out everywhere does not revoke them and they stay valid until they expire.
