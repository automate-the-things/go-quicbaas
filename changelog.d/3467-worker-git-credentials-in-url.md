### Security

- git in the Software Factory worker image refuses a remote URL that carries a
  credential (`https://user:token@host/...`): the image's system git
  configuration sets `transfer.credentialsInUrl=die`, so a clone, fetch or push
  with such a URL fails before any network call instead of storing the token in
  `.git/config`. Credential helpers and `http.extraHeader` authentication are
  unaffected; a new image probe proves both (#3467).
