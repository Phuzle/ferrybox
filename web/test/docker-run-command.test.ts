import { describe, expect, test } from "bun:test"

import { joinWords, readBytes, readPorts, readRunCommand, splitWords, writeRunCommand, type RunCommand, type RunSpec } from "../src/lib/docker-run-command"
import { isSecret, readEnvText } from "../src/lib/docker-run-env"
import { unsafeFolder } from "../src/lib/docker-run-safety"

const read = (text: string): RunCommand => {
  const c = readRunCommand(text)
  if (!c || "error" in c) throw new Error(c ? c.error : "not a docker run command")
  return c
}
const spec = (text: string) => read(text).spec

describe("a docker run command", () => {
  test("is read with all its parts", () => {
    const c = read(`docker run -d --name shop-db -p 127.0.0.1:5433:5432 -v db-data:/var/lib/postgresql/data -e POSTGRES_USER=shop -m 512m --cpus 1.5 --restart unless-stopped --network shop_default postgres:17 -c max_connections=200`)
    expect(c.spec).toEqual({
      image: "postgres:17",
      name: "shop-db",
      detach: true,
      ports: [{ host: 5433, inside: 5432, ip: "127.0.0.1" }],
      env: [{ name: "POSTGRES_USER", value: "shop" }],
      mounts: [{ volume: true, from: "db-data", to: "/var/lib/postgresql/data" }],
      memory: 512 * 1024 ** 2,
      cpus: 1.5,
      restart: "unless-stopped",
      network: "shop_default",
      command: ["-c", "max_connections=200"],
    })
    expect([c.left, c.unsafe, c.shell, c.others, c.envFiles]).toEqual([[], [], [], [], []])
  })

  test("is only one that runs a container", () => {
    for (const t of ["", "postgres:17", "docker", "docker ps -a", "docker compose run web", "docker pull run", "run nginx", "echo docker run"]) expect(readRunCommand(t)).toBeUndefined()
    for (const t of ["docker run nginx", "$ docker run nginx", "sudo docker container run nginx", "/usr/local/bin/docker run nginx", "podman run nginx", "FOO=1 docker run nginx", "docker volume create x\ndocker run nginx"]) expect(spec(t).image).toBe("nginx")
  })

  test("says what makes it unusable", () => {
    expect(readRunCommand("docker run -d")).toEqual({ error: "This command names no image." })
    expect(readRunCommand("docker run --name")).toEqual({ error: "--name has no value in this command." })
    expect(spec("docker run nginx -p").command).toEqual(["-p"])
    expect(readRunCommand("docker run -p")).toEqual({ error: "-p has no value in this command." })
    expect(readRunCommand(`docker run -e "A=b nginx`)).toEqual({ error: "A quote in this command is never closed." })
  })

  test("can go over many lines", () => {
    const want = { name: "web", image: "nginx", command: [] }
    for (const t of [
      "docker run -d \\\n  --name web \\\n  -p 80:80 \\\n  nginx",
      "docker run -d \\\r\n  --name web \\\r\n  -p 80:80 nginx\r\n",
      // Spaces after the backslash.
      "docker run -d \\  \n  --name web \\ \n -p 80:80 nginx",
      // Pasted into a field of one line, which drops the line breaks.
      "docker run -d \\  --name web \\  -p 80:80 \\ nginx",
      // The backslashes got lost.
      "docker run -d\n  --name web\n  -p 80:80 nginx",
      "# a web server\ndocker run -d --name web -p 80:80 nginx # that is all",
    ]) {
      expect(spec(t)).toMatchObject(want)
      expect(read(t).others).toEqual([])
    }
  })

  test("quotes and escapes", () => {
    expect(spec(`docker run -e 'A=it is $5' -e "B=say \\"hi\\"" -e C=a\\ b -e D='x'"y"z -e E= nginx`).env).toEqual([
      { name: "A", value: "it is $5" },
      { name: "B", value: 'say "hi"' },
      { name: "C", value: "a b" },
      { name: "D", value: "xyz" },
      { name: "E", value: "" },
    ])
    expect(spec(`docker run alpine sh -c 'echo "a b" && sleep 1'`).command).toEqual(["sh", "-c", 'echo "a b" && sleep 1'])
  })

  test("short options stand together, with a value at the end", () => {
    expect(spec("docker run -it alpine sh")).toMatchObject({ interactive: true, tty: true, image: "alpine", command: ["sh"] })
    expect(spec("docker run -dp 3000:80 nginx")).toMatchObject({ detach: true, ports: [{ host: 3000, inside: 80 }], image: "nginx" })
    expect(spec("docker run -itdp3000:80 -eA=b=c -m=1g -v=/a:/b nginx")).toMatchObject({ interactive: true, tty: true, detach: true, ports: [{ host: 3000, inside: 80 }], env: [{ name: "A", value: "b=c" }], memory: 1024 ** 3, mounts: [{ volume: false, from: "/a", to: "/b" }] })
  })

  test("--flag=value, switches with a value, and --", () => {
    expect(spec("docker run --name=a --publish=1:2 --rm=false --detach=true --memory=2g -- nginx -d")).toMatchObject({ name: "a", ports: [{ host: 1, inside: 2 }], remove: false, detach: true, memory: 2 * 1024 ** 3, image: "nginx", command: ["-d"] })
    expect(spec("docker run --rm nginx").remove).toBe(true)
  })

  test("what follows the image is the container's own", () => {
    const c = read("docker run redis redis-server --save 60 1 --privileged -v")
    expect(c.spec.command).toEqual(["redis-server", "--save", "60", "1", "--privileged", "-v"])
    expect(c.unsafe).toEqual([])
  })

  test("volumes and mounts", () => {
    expect(spec("docker run -v data:/data:ro -v ~/code:/app -v /anon -v ./here:/here -v $HOME/x:/x nginx").mounts).toEqual([
      { volume: true, from: "data", to: "/data", readOnly: true },
      { volume: false, from: "~/code", to: "/app" },
      { volume: true, from: "", to: "/anon" },
      { volume: false, from: "./here", to: "/here" },
      { volume: false, from: "~/x", to: "/x" },
    ])
    expect(spec(`docker run --mount type=bind,source=/a,target=/b,readonly --mount type=volume,src=data,dst=/data --mount dst=/anon --mount 'type=bind,"src=/a,b",dst=/c,ro=false' nginx`).mounts).toEqual([
      { volume: false, from: "/a", to: "/b", readOnly: true },
      { volume: true, from: "data", to: "/data" },
      { volume: true, from: "", to: "/anon" },
      { volume: false, from: "/a,b", to: "/c" },
    ])
    const c = read("docker run -v data:/data:ro,z --mount type=tmpfs,target=/tmp --mount type=volume,src=d,dst=/d,volume-nocopy nginx")
    expect(c.spec.mounts).toHaveLength(2)
    expect(c.left).toEqual([":z of -v data:/data:ro,z", "--mount type=tmpfs,target=/tmp", "volume-nocopy of --mount type=volume,src=d,dst=/d,volume-nocopy"])
  })

  test("ports", () => {
    expect(readPorts("8080:80")).toEqual([{ host: 8080, inside: 80 }])
    expect(readPorts("80")).toEqual([{ inside: 80 }])
    expect(readPorts("127.0.0.1::80")).toEqual([{ inside: 80, ip: "127.0.0.1" }])
    expect(readPorts("[::1]:53:53/udp")).toEqual([{ host: 53, inside: 53, udp: true, ip: "::1" }])
    expect(readPorts("0.0.0.0:3000-3001:4000-4001")).toEqual([{ host: 3000, inside: 4000, ip: "0.0.0.0" }, { host: 3001, inside: 4001, ip: "0.0.0.0" }])
    for (const bad of ["", "a:80", "80:", "99999:80", "0:80", "3000-3005:80", "1-9000:1-9000", "80:80/sctp", "1:2:3"]) expect(readPorts(bad)).toBeUndefined()
    expect(read("docker run -p web:80 nginx").left).toEqual(["-p web:80"])
    expect(spec("docker run -P nginx").allPorts).toBe(true)
  })

  test("memory, CPU and restarts", () => {
    expect(["512m", "1.5g", "1GB", "2 gib", "268435456", "10k", "5b"].map(readBytes)).toEqual([512 * 1024 ** 2, 1.5 * 1024 ** 3, 1024 ** 3, 2 * 1024 ** 3, 268435456, 10240, 5])
    for (const bad of ["", "lots", "-1g", "1x", "1.2.3g"]) expect(readBytes(bad)).toBeUndefined()
    expect(spec("docker run --restart on-failure:5 nginx")).toMatchObject({ restart: "on-failure", tries: 5 })
    expect(read("docker run --memory much --cpus two --restart sometimes nginx").left).toEqual(["--memory much", "--cpus two", "--restart sometimes"])
    // 0 is Docker's word for no limit.
    expect(spec("docker run -m 0 --cpus 0 nginx")).toMatchObject({ memory: undefined, cpus: undefined })
  })

  test("networks", () => {
    expect(spec("docker run --net shop_default nginx").network).toBe("shop_default")
    expect(spec("docker run --network bridge nginx").network).toBeUndefined()
    expect(read("docker run --network name=shop,alias=db nginx")).toMatchObject({ spec: { network: "shop" }, left: ["alias=db of --network name=shop,alias=db"] })
    expect(read("docker run --network none nginx")).toMatchObject({ spec: { network: "none" }, left: [] })
    expect(read("docker run --network a --network b nginx")).toMatchObject({ spec: { network: "a" }, left: ["--network b"] })
  })

  test("lists what it has no place for, and still finds the image", () => {
    const c = read("docker --context colima run --user 1000 -w /app -h box --init --label 'a=b c' --entrypoint= --log-opt max-size=10m --new-thing -dZ nginx:1 run")
    expect(c.left).toEqual(["--context colima", "--user 1000", "-w /app", "-h box", "--init", "--label 'a=b c'", "--entrypoint=''", "--log-opt max-size=10m", "--new-thing", "-Z"])
    expect(c.spec).toMatchObject({ image: "nginx:1", detach: true, command: ["run"] })
  })

  test("names what only a terminal can fill in", () => {
    const c = read(`docker run --env-file ./.env --env-file=~/b.env -e TOKEN -e "KEY=$KEY" -v "$(pwd)/data:/data" -v \${PWD}:/app -v $HOME/x:/x nginx`)
    expect(c.envFiles).toEqual(["./.env", "~/b.env"])
    expect(c.spec.env).toEqual([{ name: "TOKEN" }, { name: "KEY", value: "$KEY" }])
    expect(c.shell).toEqual(["$KEY", "$(pwd)", "${PWD}"])
    expect(c.spec.mounts[0]).toEqual({ volume: false, from: "$(pwd)/data", to: "/data" })
  })

  test("names the other commands around it", () => {
    const c = read("docker pull nginx && docker run -d nginx > /dev/null 2>&1; docker ps | grep nginx")
    expect(c.spec).toMatchObject({ image: "nginx", command: [] })
    expect(c.others).toEqual(["docker pull nginx", "docker ps", "grep nginx"])
  })

  test("refuses what gives a container too much", () => {
    const unsafe = (o: string) => read(`docker run ${o} nginx`).unsafe.map((u) => u.option)
    for (const o of ["--privileged", "--privileged=true", "--network host", "--net=host", "--network name=host", "--pid host", "--ipc=host", "--userns host", "--cap-add SYS_ADMIN", "--device /dev/sda", "--security-opt seccomp=unconfined", "--use-api-socket"]) expect(unsafe(o)).toEqual([o])
    for (const o of ["--privileged=false", "--network hosts", "--pid container:a", "--cap-drop ALL", "--security-opt no-new-privileges"]) expect(unsafe(o)).toEqual([])
  })
})

describe("writing the command", () => {
  test("a short one is one line", () => {
    expect(writeRunCommand({ image: "nginx", name: "web", detach: true, ports: [{ host: 8080, inside: 80, ip: "127.0.0.1" }], env: [], mounts: [], restart: "no", command: [] })).toBe("docker run -d --name web -p 127.0.0.1:8080:80 nginx")
  })
  test("reads back as the same", () => {
    const s: RunSpec = {
      image: "ghcr.io/me/app:1.2",
      name: "app",
      detach: true,
      interactive: true,
      tty: true,
      remove: true,
      allPorts: true,
      ports: [{ host: 53, inside: 53, udp: true, ip: "::1" }, { inside: 80 }, { inside: 81, ip: "127.0.0.1" }, { host: 8080, inside: 8080 }],
      env: [{ name: "A", value: "it's $HOME, \"quoted\"\nand long \\" }, { name: "B", value: "" }, { name: "C" }],
      mounts: [{ volume: true, from: "data", to: "/data", readOnly: true }, { volume: false, from: "~/my code", to: "/app" }, { volume: true, from: "", to: "/anon" }, { volume: false, from: "/a:b,c", to: "/c" }],
      memory: 1.5 * 1024 ** 3,
      cpus: 0.5,
      restart: "on-failure",
      tries: 3,
      network: "shop_default",
      command: ["sh", "-c", "echo 'a b' | cat; sleep 1", ""],
    }
    const text = writeRunCommand(s)
    expect(text).toContain(" \\\n  ")
    expect(text).toContain("-v ~/'my code:/app'")
    expect(read(text)).toEqual({ spec: s, left: [], unsafe: [], envFiles: [], shell: [], others: [] })
  })
  test("words", () => {
    expect(splitWords("sh -c 'a b'")).toEqual(["sh", "-c", "a b"])
    expect(splitWords("sh 'a")).toBeUndefined()
    expect(joinWords(["a", "b c", "it's", ""])).toBe(`a 'b c' 'it'\\''s' ''`)
  })
})

describe("a .env text", () => {
  test("is read line by line", () => {
    const { env, bad } = readEnvText(`# shop\nexport A=1\nB = two words # why\nC="a\\nb # c"\nD='$x'\nE=\nURL=http://x/#top\r\nK="-----BEGIN\nabc\n-----END"\nnot this\nA=2`)
    expect(env).toEqual([
      { name: "A", value: "2" },
      { name: "B", value: "two words" },
      { name: "C", value: "a\nb # c" },
      { name: "D", value: "$x" },
      { name: "E", value: "" },
      { name: "URL", value: "http://x/#top" },
      { name: "K", value: "-----BEGIN\nabc\n-----END" },
    ])
    expect(bad).toEqual(["not this"])
  })
  test("which values are secret", () => {
    for (const n of ["POSTGRES_PASSWORD", "PGPASSWORD", "API_KEY", "apiKey", "AWS_SECRET_ACCESS_KEY", "GITHUB_TOKEN", "DATABASE_URL", "MEILI_MASTER_KEY", "DB_PASS"]) expect(isSecret(n)).toBe(true)
    for (const n of ["POSTGRES_USER", "PORT", "LOG_LEVEL", "KEYBOARD", "POSTGRES_HOST_AUTH_METHOD", "TZ", "PASSENGER"]) expect(isSecret(n)).toBe(false)
    expect(isSecret("CACHE", "redis://:hunter2@cache:6379")).toBe(true)
    expect(isSecret("CACHE", "redis://cache:6379")).toBe(false)
  })
})

describe("folders a container may not have", () => {
  test("Docker's socket, the whole Mac, the home folder", () => {
    for (const p of ["/var/run/docker.sock", "/private/var/run/docker.sock", "/VAR/run/", "/run", "~/.colima/default/docker.sock", "~/.docker/run", "/Users/me/.colima", "/", "//", "/.", "/Users", "/Users/", "/System/Volumes/Data", "/Volumes/Macintosh HD/Users", "~", "~/", "/Users/me", "/users/Me/", "/Users/me/code/..", "~/code/../..", "/private"]) expect([p, !!unsafeFolder(p)]).toEqual([p, true])
  })
  test("not the ones inside", () => {
    for (const p of ["~/code", "/Users/me/code", "/Users/Shared", "/tmp/x", "/private/tmp", "/var/folders/ab", "/Volumes/Disk/data", "~/docker", "/opt/run"]) expect([p, unsafeFolder(p)]).toEqual([p, undefined])
  })
})
