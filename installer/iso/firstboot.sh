#!/usr/bin/env bash
# installer/iso/firstboot.sh: the first boot of a machine the install image
# set up (garrison-firstboot.service), on its console. It runs Garrison's
# installer from /opt/garrison: with the answers the image brought
# (/etc/garrison/answers.env), or else the setup screen asks for them.
# Done, it says where to go on, also above every login prompt
# (/etc/issue.d/garrison.issue); failed, it says where the log is, and
# runs again at the next boot.
set -uo pipefail
cd /opt/garrison
log=/var/log/garrison-install.log
answers=/etc/garrison/answers.env
clear
echo "Garrison: setting up this machine. This takes 15 to 30 minutes."
echo "The log: $log"
echo
args=()
[ -s "$answers" ] && args=(--answers "$answers")
# Through script(1), so the installer has the console as its terminal, for
# the setup screen, and everything is in the log too.
script --quiet --return --command "./install.sh ${args[*]}" "$log"
rc=$?
if [ $rc = 0 ]; then
  mkdir -p /etc/garrison /etc/issue.d
  touch /etc/garrison/installed
  link=$(cat /etc/garrison/setup-link 2>/dev/null || true)
  {
    echo "Garrison is installed on \\n (\\4)."
    [ -z "$link" ] || echo "Finish its setup in a browser: $link"
    echo
  } > /etc/issue.d/garrison.issue
  echo
  echo "Garrison is installed."
  [ -z "$link" ] || echo "Finish its setup in a browser: $link"
else
  echo
  echo "The installer failed ($rc). Its log: $log"
  echo "It runs again at the next boot; or log in and run: sudo /opt/garrison/install.sh"
fi
echo
echo "A login prompt follows in a minute."
sleep 60
exit 0
