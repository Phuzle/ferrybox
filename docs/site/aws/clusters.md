---
title: AWS clusters
description: Add an EKS cluster to kubectl and reach a service inside it from your computer.
---

A cluster runs containers with Kubernetes. The Clusters page adds an EKS cluster of AWS to `kubectl`, and opens tunnels to what runs inside.

## When you need it

- `kubectl` should know a cluster of your company.
- You want to open an internal web page or database that runs in a cluster.

You need `kubectl` and a profile that is [signed in](sign-in.md).

## What you see

- [Clusters](dashboard:/aws/clusters) lists the EKS clusters of a profile, and if each one is in your kubeconfig. The **kubeconfig** is the file where `kubectl` finds its clusters.
- [Contexts](dashboard:/aws/contexts) lists what is in that file. A **context** is one cluster and how you sign in to it. The current one is where `kubectl` goes if you do not say anything else.

## Add a cluster

Choose **Add to kubeconfig**. ferrybox makes a backup of the file and lets the AWS CLI add the cluster.

```bash
ferrybox aws eks ls shop-Admin
ferrybox aws eks add -alias shop shop-Admin shop-cluster
```

`-alias` gives the context a short name. Without it, the name is the long ARN of the cluster.

## Change the current context

Choose **Use** on the Contexts tab.

```bash
ferrybox kube contexts
ferrybox kube use shop
```

> [!WARNING]
> This changes the context for every terminal. Look twice before you run something that deletes.

## Open a tunnel to a service

Open the cluster, choose **Open tunnel**, and give the namespace, the service or pod, and the two ports.

```bash
ferrybox forwards add -kube shop -n web svc/admin 8080:80
```

Then open `http://localhost:8080`. ferrybox keeps it up, as every [tunnel](../ssh/tunnels.md).

## Take it back

- **A tunnel**: switch it off, or remove it, on the [Tunnels](dashboard:/tunnels) page.
- **The current context**: choose **Use** on the one from before.
- **A cluster in the kubeconfig**: on the [Contexts](dashboard:/aws/contexts) tab, open the menu of its row and choose **Remove from kubeconfig…**. ferrybox makes a backup first. The cluster itself stays in AWS. In a terminal, use `kubectl config delete-context NAME`.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| The context does not answer | The AWS sign-in has ended, or the cluster is only in a private network | [Sign in](sign-in.md#sign-in-again), or turn on the VPN |
| You may not see anything in the cluster | AWS lets you in, but the cluster does not | Ask for access to the cluster itself |
| The tunnel starts again and again | The pod restarts, or the port is wrong | Read the log of the tunnel |
