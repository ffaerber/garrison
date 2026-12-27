# shellcheck shell=bash
# iso: a machine set up from the install image (installer/iso), as from a
# USB stick. steps.sh builds the image with test/answers/iso.env and boots
# it in an empty VM (fresh_iso): Ubuntu's installer installs by itself, the
# VM starts from its disk, and the first boot runs Garrison's installer on
# the console (garrison-firstboot.service). Here, what that left.

# setup_answers: the setup's link gives its page. The link keeps its token
# in a cookie and sends the browser on to /setup, which curl follows with it.
setup_answers() { test "$(web -L -b '' -o /dev/null -w '%{http_code}' "$link")" = 200; }

section_iso() {
  echo "# the first boot"
  check "the first boot installed Garrison"   test -e /etc/garrison/installed
  check "from the image's copy, /opt/garrison" test -x /opt/garrison/install.sh
  check "with the image's answers"           grep -qx 'DOMAIN=home.test' /etc/garrison/answers.env
  check "it says the next boot need not run it" grep -q 'ConditionPathExists=!/etc/garrison/installed' /etc/systemd/system/garrison-firstboot.service
  check "the machine is catterick"           test "$(hostname)" = catterick
  check "and so is its node"                 kubectl get node catterick
  check "the installer's log is kept"        grep -q "Waiting for Kubernetes" /var/log/garrison-install.log
  check "for root alone"                     test "$(stat -c %a /var/log/garrison-install.log)" = 600
  check "without the recovery key"           bash -c '! grep -q AGE-SECRET-KEY- /var/log/garrison-install.log'
  echo "# where to go on"
  link=$(cat /etc/garrison/setup-link)
  check "the login prompt gives the setup's link" grep -qF "$link" /etc/issue.d/garrison.issue
  check "and the machine's address"          grep -qF '\4' /etc/issue.d/garrison.issue
  echo "# the platform"
  check "every pod of the platform runs"     test/e2e/ready.sh 600
  # The first boot ends with the platform still starting: its pods first.
  check "the setup page answers"             until_true 300 setup_answers
  check "the Git server answers"             test "$(web -o /dev/null -w '%{http_code}' "https://git.garrison.$DOMAIN/v1/health")" = 200
  check "Keycloak answers"                   test "$(web -o /dev/null -w '%{http_code}' "https://keycloak.garrison.$DOMAIN/realms/garrison/.well-known/openid-configuration")" = 200
  check "the pool is a file on the system disk" bash -c 'zpool list -H -o name | grep -qx garrison'
}
