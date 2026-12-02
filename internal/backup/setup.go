package backup

import (
	"context"
	"fmt"
	"strings"
)

// DriveRemote is the Google Drive remote the steps make under the crypt one.
const DriveRemote = "ox-gdrive"

// CheckSetup checks that rclone runs, that the remote is crypt, and that it
// can be reached. An error wrapping ErrNotSetUp means a step is missing.
func CheckSetup(ctx context.Context, o Options) error {
	rc := rclone{bin: o.Rclone}
	if err := rc.checkCrypt(ctx, o.Remote); err != nil {
		return err
	}
	if _, err := rc.run(ctx, "mkdir", o.Remote); err != nil {
		return fmt.Errorf("%w (if the Google sign-in expired: rclone config reconnect %s:)", err, DriveRemote)
	}
	_, err := rc.run(ctx, "lsf", "--max-depth", "1", o.Remote)
	return err
}

// Steps is what Ashvin does once, by hand, to set backups up. ox never signs
// in to Google and never sees the passwords.
func Steps(remote string) string {
	name, _, _ := strings.Cut(remote, ":")
	if name == "" {
		name = strings.TrimSuffix(DefaultRemote, ":")
	}
	return fmt.Sprintf(`Backups need an rclone crypt remote named %[1]s over your personal Google
Drive. Use your personal Gmail at every Google step, never the Different one.

1. Install rclone, if it isn't:
     brew install rclone

2. Make your own Google OAuth client. rclone's shared one is being retired.
   a. Open https://console.cloud.google.com/projectcreate as your personal
      Gmail and create a project named ox-backup.
   b. APIs & Services > Library > Google Drive API > Enable.
   c. Google Auth Platform > Get started: app name ox-backup, audience
      External, your Gmail as the contact.
   d. Data Access > Add or remove scopes: add .../auth/drive.file. Save.
   e. Audience > Publish app. In testing, the sign-in expires every 7 days.
   f. Clients > Create client > Desktop app, named ox-backup. Copy the client
      ID and the client secret.

3. Make the Drive remote. A browser opens: pick your personal Gmail and allow.
   If Google says it hasn't verified the app, choose Advanced > Go to
   ox-backup: the app is yours.
     rclone config create %[2]s drive scope=drive.file client_id=<client ID> client_secret=<client secret>

4. Make the encrypted remote over it:
     rclone config create %[1]s crypt remote=%[2]s:ox-backup --all
   Answer: Enter, Enter, g, 256, y, g, 256, y, n.
   That keeps file and folder names encrypted and has rclone generate a
   password and a salt. Save both in your password manager as you go: without
   them no backup can be read, on this Mac or any other.

5. Check it: ox backup setup
`, name, DriveRemote)
}
