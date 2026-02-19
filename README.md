# nodebb-connect (reassign original authors)

This tool fixes imported NodeBB topics where all posts were created by a single “import” user, but each post contains a marker like:

- `**Original author:** <nick>`

It will:

1. Fetch the topic and iterate through all its posts (with pagination).
2. For each post that contains the marker, extract `<nick>`.
3. Optionally apply a nickname mapping (`old=new`) for cases where usernames changed.
4. Look up the target user’s `uid` using the `/api/users` endpoint.
5. Reassign post ownership in batches using NodeBB write API.
6. Optionally remove the `Original author` marker line from post content.

## Requirements

- Access to the NodeBB instance base URL.
- An authenticated session cookie file (Netscape `cookies.txt`) for an account allowed to change post ownership and edit posts (admin/mod).

## Usage

### Basic (reassign + clean marker lines)
```bash
go run ./cmd/nodebb-connect \
  -nodebb "http://localhost:4567" \
  -cookies "./cookies_admin.txt" \
  -tid 6