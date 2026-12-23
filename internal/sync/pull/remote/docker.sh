# Finds the docker program: a non-login shell's PATH often lacks it.
D=
for d in docker /usr/bin/docker /usr/local/bin/docker /snap/bin/docker /opt/homebrew/bin/docker "$HOME/.docker/bin/docker" "$HOME/.orbstack/bin/docker"; do
	if command -v "$d" >/dev/null 2>&1; then
		D=$d
		break
	fi
done
if [ -z "$D" ]; then
	echo "FBX:nodocker"
	exit 0
fi
