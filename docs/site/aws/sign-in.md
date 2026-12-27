---
title: AWS sign-in
description: Sign in to AWS once a day, see which profiles work, and change your AWS config safely.
---

Many companies let you into AWS with one web page, called SSO or IAM Identity Center. ferrybox signs you in there, tells you before a sign-in ends, and keeps your AWS config tidy.

You need the AWS CLI. `ferrybox aws tools` says what is missing, and `ferrybox aws tools -install` offers to install it.

## When you need it

- You use `aws`, `kubectl` or Terraform, and often see that a token has expired.
- You have many accounts and roles, and do not want to write them into a file by hand.
- Your AWS keys are plain text in `~/.aws/credentials`.

## Two words

- A **session** is one sign-in page of one company. Your browser signs you in, and it lasts some hours.
- A **profile** is one account with one role, such as `shop-ReadOnly`. Commands use a profile: `aws s3 ls --profile shop-ReadOnly`. Several profiles share one session.

## What you see

- [SSO](dashboard:/aws/sso) lists your sessions, and under **Left** how long each sign-in still works.
- [Profiles](dashboard:/aws/profiles) lists your profiles, and whether each one works now.

ferrybox reads `~/.aws/config`, so what you had before is there too.

## Add a session

1. On the SSO page choose **Add session**.
2. Give it the **Start URL** of your company, such as `https://example.awsapps.com/start`, its region, and a short name.
3. You see what will change. Choose **Write ~/.aws/config**.
4. Sign in in the browser. Compare the code there with the one in ferrybox.
5. Pick the accounts and roles you want. Each one becomes a profile.

```bash
ferrybox aws sso add -name work -start-url https://example.awsapps.com/start -region eu-west-1
ferrybox aws login work
ferrybox aws profiles add -session work -all
```

## Sign in again

Choose **Sign in** or **Renew** on the line of the session, or run `ferrybox aws login work`. ferrybox tells you 15 minutes before a sign-in ends. To change that: `ferrybox aws default -warn 30m`.

`ferrybox aws status` checks each profile and prints who you are.

## Choose a default profile

On the Profiles page, open the menu of a profile and choose **Make default**. New shells use it if this line is in your `~/.zshrc` or `~/.bashrc`:

```bash
eval "$(ferrybox aws env)"
```

`ferrybox aws default shop-ReadOnly` does the same, and `ferrybox aws default -clear` or **Clear default** takes it back. Your AWS files do not change.

## Move plain keys into the Keychain

If a profile says that its keys are not protected, they are plain text in `~/.aws/credentials`. Open the profile and choose **Move to Keychain**. The `aws` command goes on working: it asks ferrybox for the keys each time.

```bash
ferrybox aws keys move old-profile
ferrybox aws keys restore old-profile   # puts them back into the file
```

> [!WARNING]
> The backup from before the move still has the keys as plain text, so that you can undo it. When you no longer need that, delete the backup in `~/.aws/ferrybox/backups`.

## Take it back

Every change to your AWS files is listed under [Config history](dashboard:/aws/history). The **Changes** button on the SSO page opens it. Choose **Revert…** on a line to put back what was there before. You see first what comes back, and what cannot.

```bash
ferrybox aws history
ferrybox aws revert ID
```

- It keeps the newest 50 changes, for at most 90 days.
- **Delete** on a session removes it and its profiles from your config. Revert brings them back. Then sign in again.
- **Sign out** ends the sign-in on this computer. The other way is to sign in again.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| The sign-in has ended | It lasts only some hours, as your company set it | **Sign in** |
| No access to an account | You do not have that role any more | Ask the person who manages AWS in your company |
| A command uses the wrong account | Another `AWS_PROFILE` is set in that terminal | `echo $AWS_PROFILE`, then open a new terminal |
| Revert says that later changes are lost too | Something changed in the file after that change | Read the list, and only then agree |
