import { createHash } from 'node:crypto';

// Bloem: the Velvet account id the Silo façade shows the apps (`user.id`, and Task 3's
// `user_id`/`profile_id`). It must equal the id Core keys the play log by, so it is computed exactly
// as Core does for an OIDC user:
//   httpapi.PrincipalIdentityDigest(principal)
//     = storage.SubjectDigest(principalIdentity(principal))        (authorization.go)
//     = hex(SHA-256("oidc_user" + "\x00" + issuer + "\x00" + subject))  (client_policy.go)
// The issuer is the one Core verified in the access token, i.e. the discovered Authentik issuer.

/** Core's account digest for an OIDC user: lower-case hex SHA-256, 64 characters. */
export function velvetAccountDigest(issuer, subject) {
  if (
    typeof issuer !== 'string' ||
    issuer === '' ||
    typeof subject !== 'string' ||
    subject === ''
  ) {
    throw new TypeError('velvetAccountDigest needs an issuer and a subject');
  }
  return createHash('sha256').update(`oidc_user\0${issuer}\0${subject}`, 'utf8').digest('hex');
}
