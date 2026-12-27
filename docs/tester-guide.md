# Guide for testers

How to use the web app, step by step. You need a browser and an account, nothing else.

The tool breaks a service on purpose for a short time, watches whether the rest still works, and **always undoes it**. It can also find out how much traffic a service can take.

> **Test environments only.** Never use it on production, and tell the people who share the environment before you start.

## What's new

Newest first. This guide is updated with every new feature.

| Date | What | Read |
|---|---|---|
| 2026-12-24 | **Old results can be removed** by an administrator. If a link leads to a run that is gone, the page says so | [For administrators](#for-administrators) |
| 2026-12-24 | **Four new faults in the environment `mesh`:** a service that never answers, connections that are cut, a narrow line, and answers in small pieces | [Which connection fault?](#which-connection-fault) |
| 2026-12-24 | **Protected services stay protected.** The owner of a service can say how many of its copies must stay. **Kill a pod** respects that: the test is **Skipped** and names the rule | [Protected services](#protected-services) |
| 2026-12-24 | **The app notices when somebody changes the service during your test.** After a deploy the test ends without a verdict and says why, instead of blaming the service. Smaller changes are listed under the result | [Someone changed the service](#someone-changed-the-service) |
| 2026-12-24 | **Pipelines can start your experiments.** After a new version of a service is installed for testing, a tool such as Jenkins starts a saved experiment and stops the release if it finds a weakness | [Started by a pipeline](#started-by-a-pipeline) |
| 2026-12-24 | **One app for several clusters.** Each cluster is an environment of its own in the list. You choose it in the experiment, and nothing else changes for you | [Choose the environment](#choose-the-environment) |
| 2026-12-24 | **Experiments that start by themselves.** On the new page **Schedules** you choose the days and the time, or a surprise at a random moment | [Start by itself](#start-by-itself) |
| 2026-12-24 | **Safety rules can change from one day to the next.** An administrator can allow shorter runs, fewer targets, fewer faults or only certain hours, for example in a release week. The form always shows what counts now | [Safety rules](#safety-rules) |
| 2026-12-24 | **Find old results, and see who did what.** Two new pages: **Results** and **Audit log**. Both can be downloaded for Excel | [Find an old result](#find-an-old-result) |
| 2026-12-23 | **The app can run in a cluster.** Then it has an address of its own that everybody can open, and nothing else changes for you. If the app is updated while your experiment runs, the experiment may end without a verdict: start it again | [Before you start](#before-you-start) |
| 2026-12-23 | **Messages in Microsoft Teams.** The channel of your team tells you when a run waits for your approval, needs attention or found a weakness, if your administrator has set it up | [Messages in Microsoft Teams](#messages-in-microsoft-teams) |
| 2026-12-23 | **Opening hours.** An environment can say on which days and at which times experiments may run | [Opening hours](#opening-hours) |
| 2026-12-23 | **Teams and approvals.** A service can belong to a team. If you test the service of another team, your run waits until that team has approved it | [Services of another team](#services-of-another-team) |
| 2026-12-23 | **Forgotten faults end by themselves.** If the part that does the work breaks down, a slow connection or a stopped service is repaired 2 to 3 minutes after the planned end at the latest | [When something goes wrong](#when-something-goes-wrong) |
| 2026-12-23 | **How much traffic a service can take.** The app raises the traffic step by step and tells you where it breaks | [Find the traffic limit](#find-the-traffic-limit) |
| 2026-12-23 | **Extra traffic during a fault:** steady, growing, or a sudden rush | [Add extra traffic](#add-extra-traffic-to-a-fault) |
| 2026-12-23 | The 10 demo services also run in the environment `cluster` | [Faults](#in-the-environment-cluster) |
| 2026-12-22 | Six network, processor and memory faults in the environment `cluster` | [Faults](#in-the-environment-cluster) |
| 2026-12-22 | The web app | [Your first experiment](#your-first-experiment) |

## Contents

| I want to… | Read |
|---|---|
| Sign in and know what I may do | [Before you start](#before-you-start) |
| Try it once | [Your first experiment](#your-first-experiment) |
| Choose a good test | [What do you want to test?](#what-do-you-want-to-test) |
| Say what "still works" means | [Health checks](#health-checks) |
| Watch or stop a run | [While it runs](#while-it-runs) |
| Run a test every week, or by surprise | [Start by itself](#start-by-itself) |
| Let a pipeline run a test before each release | [Started by a pipeline](#started-by-a-pipeline) |
| Know what an experiment may do at most | [Safety rules](#safety-rules) |
| Know at which times I can start | [Opening hours](#opening-hours) |
| Test the service of another team, or approve a run | [Services of another team](#services-of-another-team) |
| Know what a message in Teams means | [Messages in Microsoft Teams](#messages-in-microsoft-teams) |
| Understand the result | [Reading the result](#reading-the-result) |
| Solve a problem | [When something goes wrong](#when-something-goes-wrong) |
| Manage accounts and limits | [For administrators](#for-administrators) |

## Before you start

1. Open the address of the app. Your administrator tells you which one. If it runs on your own computer, it is http://localhost:8088.
2. Sign in with the name and password from your administrator.
3. Choose your name at the top right to change the password.

| Your role | You may |
|---|---|
| `viewer` | See everything, and press **Stop everything** |
| `engineer` | Also create, start, plan and abort experiments, and approve runs on the services of your team |
| `admin` | Also manage users, teams, traffic limits and safety rules, approve for any team, and allow runs again after **Stop everything** |

**The menu:**

| Page | What it shows |
|---|---|
| **Dashboard** | What runs now, and the last results |
| **Schedules** | Experiments that start by themselves, and when |
| **Results** | Every experiment that has ended, also old ones |
| **Audit log** | Who did what, and when |
| **Experiments** | All saved experiments: open, copy, export, import, archive |
| **Approvals** | Runs that wait for a team. The number in the menu shows how many wait for **you** |
| **Needs attention** | Faults that could not be undone. Normally empty |
| **Users**, **Teams**, **Traffic limits**, **Safety rules** | For administrators only |

## Your first experiment

*"Reviews are nice to have. If they get slow, the shop must still work."*

1. Choose **New experiment**.
2. **What it is:** enter a name, such as `reviews slow`. Environment: `mesh`.
3. **What do you want to test?** Leave **What happens when something breaks**.
4. **What to break:** fault **Slow connection**, proxy `reviews`, latency `1000` milliseconds.
5. **For how long:** `45s`.
6. **Health checks:** **Error rate** of service `gateway`, at most `0.01`. That is 1 %.
7. Choose **Dry run**. It shows what would be hit and the numbers of this moment. Nothing is broken.
8. Choose **Save and start**, and confirm with **Start**.

You now see the run live. After about two minutes the result is **Passed**: the shop has a replacement answer when `reviews` is slow.

**Now find a weakness.** Open the experiment again, change the proxy to `payments`, the latency to `2000` and the time to `90s`, then **Save and start**. The result is **Failed**: `orders` can't work without `payments` and gives up waiting after 1.2 seconds.

## What do you want to test?

| Your question | Choose |
|---|---|
| Does the shop still work if one part is slow or gone? | [A fault](#choose-a-fault) |
| And if many people come at the same time? | A fault with [extra traffic](#add-extra-traffic-to-a-fault) |
| How many requests per second can it take? | [The traffic limit](#find-the-traffic-limit) |

### Choose the environment

An environment is a place where services run, for example the demo services on one computer, or one Kubernetes cluster. Your administrator decides which ones are in the list and what they are called.

- The experiment breaks and measures services **in this environment only**.
- Each environment has its own faults, services, traffic limit, safety rules and opening hours. If you change the environment of an experiment, look at the whole form again.
- Runs in different environments don't wait for each other.
- **Stop everything** stops the runs in **all** environments.

### Choose a fault

The list shows only the faults that the chosen environment allows.

#### In the environment `mesh`

| Fault | Use it to ask | Good first try | What you should see |
|---|---|---|---|
| **Slow connection** | What if a service answers late? | `reviews`, 1000 ms, 45s | **Passed**. With `payments` and 2000 ms: **Failed** |
| **No answer** | What if a service never answers? | `payments`, nothing else, 45s | **Failed**: `orders` waits 1.2 seconds for every answer, then gives up |
| **Cut connections** | What if the connection breaks off? | `reviews`, nothing else, 45s | **Passed**: the others do without `reviews` at once |
| **Narrow line** | What if only a little data gets through? | `payments`, 1 kilobyte per second, 45s | **Passed**: answers come 0.1 seconds later, nobody notices |
| **Answers in small pieces** | What if an answer arrives in drops? | `payments`, pieces of 20 bytes, pause 40 ms, 45s. Add a check: **Slowest 1% of requests** of `orders`, at most `0.5` seconds | **Failed**, without one error: `orders` got too slow |
| **Stop a container** | What if one copy of a service disappears? | Label `com.docker.compose.service`, value `inventory`; mode `stop`; 50 percent; must stay healthy: 1 | A short bump, then the other copy does the work: **Passed** |
| | What if one copy hangs? | The same with `pricing`, mode `pause` | **Failed**: callers wait for answers that never come |

Only `catalog`, `pricing`, `inventory` and `orders` have two copies. The tool never stops the last copy: such a run is **Skipped**. Use **No answer** instead.

##### Which connection fault?

**Slow connection**, **No answer**, **Cut connections**, **Narrow line** and **Answers in small pieces** disturb the connection to the service that you choose as **Proxy**. The service itself goes on working.

| Choose | If you want to know whether the others… |
|---|---|
| **No answer** | give up waiting in time. This is the hardest case: a service without a time limit hangs as well |
| **Cut connections** | cope with an error, and try again or do without |
| **Slow connection** | still work when everything takes longer |
| **Narrow line** | cope with large answers. Small ones hardly change |
| **Answers in small pieces** | look at the whole time, and not only at the first piece |

- **Toxicity** is the share of connections that are disturbed: `0.3` is about every third one.
- **Stream** says what is disturbed: `downstream` is the answer, `upstream` the request. Leave the default, unless you know why.
- Add a check of the **response time** as well as the error rate. Some of these faults only make a service slow.

#### In the environment `cluster`

It may be missing on your installation. Each fault hits one of the two copies of a service, unless you choose more.

| Fault | Use it to ask | Good first try | What you should see |
|---|---|---|---|
| **Kill a pod** | Is a new copy started, and does nobody notice? | `payment-service`, 1 | A new copy appears within seconds |
| **Slow network** | What if a service gets slower, but still answers? | `payments`, 100 ms | `orders` gets slower, nothing fails |
| **Lose packets** | What if the network is bad? | `pricing`, 10 percent | Some slow answers, few errors |
| **Cut off from a service** | What if two services can't reach each other? | `payment-service`, other service `loadgen` | The requests between them stop |
| **Name lookup fails** | What if a service can't find the address of another? | `catalog`, other service `pricing` | Errors from that copy: **Failed** |
| **Busy CPU** | What if the processor is busy? | `orders`, 1 worker, 80 percent | Slower answers |
| **Full memory** | What if memory gets short? | `inventory`, 100 megabytes | Nothing, if the service has enough room |

**How many:** start with one copy, and leave at least one healthy. That is what **Must stay healthy** is for.

##### Protected services

The owner of a service can tell the cluster how many copies must always stay. This rule is called a **disruption budget**, and **Kill a pod** respects it:

| What you see | It means | What to do |
|---|---|---|
| **Skipped**: "protected by the disruption budget …: it needs 2 healthy pods, and there are 2" | No copy may go at the moment. Nothing was touched | If a copy was just missing, try again in a few minutes. Otherwise ask the owner of the service |
| **No verdict**: "only 1 of 2 targets could be hit" | You wanted to kill more copies than the rule allows. The first one is replaced by itself | Choose fewer copies |

A **Dry run** shows the first case before you start. The other faults remove no copy, so the rule doesn't count for them.

### Add extra traffic to a fault

Many problems only show under a rush. The demo services always get 30 requests per second. In **Extra traffic** you can add more while the fault is active.

| Pattern | What it does | Good first try |
|---|---|---|
| **Always the same** | The same rate from before the fault until the recovery | 60 per second |
| **Grows while the fault is active** | From one rate up to another | 20 up to 90 |
| **Sudden rush while the fault is active** | A short peak in the middle | 20, highest 90, for 20s |

The hint below the field shows the most you may send. An administrator can change it. If the services are unhealthy with the extra traffic alone, nothing is broken and the run is **Skipped**.

### Find the traffic limit

*"How many requests per second can the shop take?"* Nothing is broken here: only the traffic grows, step by step, until a health check breaks.

1. Choose **New experiment**, give it a name, and choose **How much traffic it can take**.
2. **How much traffic:** the form suggests 25, 50, 75, 100 and 125 requests per second, one minute each. The line below the fields shows the steps and how long they take.
3. **Must hold at least:** leave it empty to just measure. With a number, such as `100`, the run can pass or fail.
4. **Health checks:** **Error rate** of `gateway`. Choose **Add health check** and **Slowest 1% of requests** to notice slow answers too.
5. Keep the suggested **Stop early** rule: it ends an overload quickly.
6. **Save and start**.

![The form of a search for the traffic limit](pictures/limit-form.png)

**What you see.** The table under **Extra traffic** gets a line for each step. The first 30 seconds of a step don't count, because the health checks look back 30 seconds and still see the step before.

![The result: the steps that held, and the one that broke](pictures/limit-result.png)

| The result says | It means |
|---|---|
| "holds 100 extra requests/s, breaks at 125" | The limit is between the two. Run it again with smaller steps in between for a more exact number |
| "holds at least 125 extra requests/s, limit not reached" | It can take more. Ask an administrator to raise the limit, and set a higher last step |
| "holds less than 25 extra requests/s" | Even the first step was too much. Start lower |
| "k6 could not send enough" | The tool was the bottleneck, not the service. The number is only a lower bound |

**Good to know:**

- The number is **extra** traffic, on top of what the services get anyway.
- It counts for this computer and this moment. Compare only runs with the same steps, the same checks and on the same machine.
- To see which service gives way first, add a check for each service you suspect, such as `orders` and `catalog`.
- During the last step real errors can happen, for everybody who uses the environment.

## Health checks

A health check says what must stay true. Without a good check, a run can't find anything.

| Check | Question | Usual limit |
|---|---|---|
| **Error rate** | How many answers are errors? | At most `0.01`, which is 1 % |
| **Slowest 1% of requests** | How long do the slowest answers take? | At most `1` second |
| **Requests per second** | Does the service still get work? | At least `0.5` |
| **Own query** | Anything else that is measured | Ask a developer for the query |

- **Check the service that customers notice**, usually `gateway`, not the one you break.
- **May be broken for** forgives a short bump, such as `10s`. Empty means: not even once.
- **Stop early** ends the run and undoes the fault when things get much worse than expected. Use wider limits there, such as an error rate above `0.2` for `10s`.

## While it runs

![A run while the fault is active](pictures/run-live.png)

| You see | It means |
|---|---|
| **Waiting for approval** | The service belongs to another team, which must [approve](#services-of-another-team) first |
| **Waiting** | Another run is ahead: each environment does one at a time |
| **Checking** | Is everything healthy before we start? |
| **Fault active** or **Raising the traffic** | The test is on. The dashed line in a chart is the limit |
| **Undoing the fault** | The fault is being removed |
| **Checking recovery** | Is everything healthy again? |

- You can close the page: the run goes on, and the page shows everything when you come back.
- **Abort** ends this run and undoes its fault. Use it when you have seen enough.
- **Stop everything**, at the top right, stops all runs of everybody. Use it when something outside your test goes wrong. Everyone may press it. An administrator must allow runs again.

## Start by itself

A weakness can come back. A schedule repeats a test every week, or tests by surprise when nobody has prepared for it.

1. Save the experiment and start it once by hand. Plan only what gives a clear result.
2. Open **Schedules** and choose **New schedule**.
3. **Name:** for example `Reviews every Monday`.
4. **What it starts:** tick one experiment. If you tick several, one of them is picked at random each time.
5. **When:** tick the days, enter the time and check the time zone. For a random moment, tick **Surprise** and enter a second time: it starts once between the two.
6. **Save.** The list shows when it starts next.

- **It runs in your name**, because you saved it last. If your account is disabled, it starts nothing until somebody else saves it.
- **The usual checks count:** safety rules, opening hours, **Stop everything**, and one test per service at a time. If one of them says no at that moment, the test is left out until the next planned time. The column **Last time** says why.
- **Services of another team** can't be planned. Ask an engineer of that team to do it.
- **If somebody changes the experiment**, the new version runs.
- **An experiment in a schedule can't be archived.** Take it out of the schedule first.
- **Pause it** with **Switch off**, for example during a release.

## Started by a pipeline

A pipeline is the tool that builds a new version of a service and installs it step by step, for example Jenkins. It can start one of your experiments after the version is installed for testing. If the experiment finds a weakness, the version doesn't go to production.

1. Save the experiment and start it once by hand. Use only one that gives a clear result every time.
2. Give it a name that no other experiment has, and tell the name to the developers of the service. Don't rename it afterwards: the pipeline finds it by its name.
3. An administrator [prepares the pipeline](#let-a-pipeline-start-experiments) once.

Its runs are on the dashboard and under **Results** like all others. **Started by** shows the name of the pipeline, and **Open the build** leads to the build that waits for the result.

- **If you change the experiment**, the next build uses the new version.
- **Abort** and **Stop everything** work as always. The build then ends without a verdict.
- **A test that is refused stops nothing by itself**, for example outside the opening hours. The build is marked as unstable, and the version is not installed in production until somebody looks at it.
- **Services of another team:** the pipeline can only start the experiment if it belongs to that team, and if somebody of that team changed the experiment last.

## Safety rules

Every environment has rules: how long a run may be, how much of a service it may hit, and which faults exist there. An administrator can make them stricter at any time.

- **Where you see them:** in the form, below the fields, for example "at most 5m". A fault that is switched off isn't in the list.
- **A saved experiment can stop fitting.** Then the start is refused, and the message says which rule and which limit. Change the experiment, or ask an administrator.
- **A run that waits is checked again when its turn comes.** If it no longer fits, its result is **Refused** and nothing was broken.
- **A run that is already active goes on** with the rules it started with.

## Opening hours

An environment can have hours in which experiments may run, for example only while people are at work. Many have none: then you can start at any time.

- **Where you see them:** under **Environment** in the experiment, for example "Experiments in mesh must start and end within these hours: Sun to Thu, 08:00 to 18:00 (Africa/Cairo)". While it is closed, the Dashboard says when it opens.
- **The whole run must fit**, with the time for the recovery and, if you add extra traffic, about a minute in which the traffic builds up. Shortly before closing time only short experiments start.
- **If you start too late**, nothing happens, and the message says from when it is possible. Save the experiment and start it then: it doesn't start by itself.
- A run that waits for its turn or for an approval must still fit when it begins. If it doesn't, it is **Refused**, or the approval must wait until the environment is open.
- **Always possible:** save, **Dry run**, **Abort** and **Stop everything**. A fault is always undone, whatever the time.

## Services of another team

A service can belong to a team. Whoever is in that team can test it at any time. Everybody else needs the team's approval. Services without a team can be tested by every engineer.

**You start such a run**

1. Start the experiment as usual. The question before the start says who will be asked, for example "It waits until team Shop has approved it".
2. The run shows **Waiting for approval**, and who has not answered yet. Nothing is broken meanwhile, and others can go on testing.
3. If your administrator has set up [messages in Microsoft Teams](#messages-in-microsoft-teams), the team gets one. Otherwise tell the team, best with the address of the run's page.
4. When every team that was asked has approved, the run takes its turn by itself.

| What happens | What to do |
|---|---|
| Someone declines | The run is **Cancelled**, and shows the reason. Talk to the team |
| Nobody answers for a day | The run is **Cancelled**. Start it again when someone is there |
| You don't need it any more | **Abort** |
| **Refused**, "must approve this now" | The service or you moved to another team meanwhile. Start it again |

A **Dry run** needs no approval.

**Your team is asked**

1. **Approvals** in the menu shows a number. Open it.
2. Choose the name of the run. **Plan** says what it will hit, with which values, and for how long. **Open experiment** shows all of it.
3. Choose **Approve**, or **Decline** with a reason. After an approval the run can start at once, so don't approve in the middle of a release.

If it says that another run uses the target, approve again when that run is done. If the environment is closed, approve when it is open. You can't approve your own run.

## Messages in Microsoft Teams

Your administrator can connect the app with a channel in Microsoft Teams. Then you don't have to look into the app all the time.

| Message | What to do |
|---|---|
| **Approval needed** | Someone wants to test a service of your team. **Open in Chaos** shows the run: approve or decline it there |
| **Needs attention** | A fault may still be active. Open the run, and follow [When something goes wrong](#when-something-goes-wrong) |
| **Weakness found** | An experiment **Failed**: the services did not stay healthy. Look at the report, then [report the weakness](#report-a-weakness) |
| **Everything was stopped** | Someone pressed **Stop everything**, and the message says why. Nothing can start until an administrator allows it again |
| **Starts soon** | A schedule starts an experiment within the next 10 minutes. If it doesn't fit now, switch the schedule off |
| **Did not start** | A schedule could not start its experiment, and the message says why. The next planned time stays |
| **Forgotten fault removed** | The part that runs the experiments broke down, and the watchdog cleaned up. Tell your administrator |

- You answer in the app, not in Teams.
- There is no message for a run that passed, was cancelled or gave no verdict.
- If Teams has a problem, the message comes later, at most an hour. The app always shows everything.

## Reading the result

| Result | It means | What to do |
|---|---|---|
| **Passed** | The system coped, or held the traffic you asked for | Write it down. Try a harder case |
| **Failed** | A health check left its limits, or the system did not recover. You found a weakness | [Report it](#report-a-weakness) |
| **Measured** | A search for the traffic limit found its answer. No goal was set, so nothing passed or failed | Write down the number |
| **No verdict** | The run ended early or something could not be measured, for example because [someone changed the service](#someone-changed-the-service). It says nothing about the system | Read the reason, then run it again |
| **Skipped** | Nothing was broken: the system was unhealthy already, too few copies would be left, or the service is [protected](#protected-services) | Read the reason. Wait or repair, then run it again |
| **Refused** | The safety rules don't allow it | Read the reason. Ask an administrator if you need it |
| **Error** | The run could not be carried out | Read the reason. Ask a developer if it stays |
| **Needs attention** | A fault may still be active | Act now: [see below](#when-something-goes-wrong) |

### Someone changed the service

Test environments are shared. In the environment `cluster`, the app watches the service that you test and tells you what others do to it during your run:

| What happened | What you see | What to do |
|---|---|---|
| A new version was installed, or the service was restarted | **No verdict**: "a deploy happened during the run". The fault is undone at once | Wait until the deploy is done, then start the experiment again |
| The service or its namespace was deleted | **Error**: "the target was deleted during the run" | Ask who deleted it |
| Copies were added or removed, or moved to another machine | The normal result, and below it **This also changed during the run** with a list | Read the list before you trust the result. If a **Failed** surprises you, run it again |

- If a health check had already failed before the deploy, the result stays **Failed**. The deploy is in the list.
- The app only watches the service that you test. If another service on which it depends gets a new version meanwhile, you have to know that yourself.
- In the environment `mesh`, and in a search for the traffic limit, there is no such list.

### Report a weakness

Send the developers:

1. The address of the run's page. It has the charts, the steps and the reason.
2. What you broke, or the number of requests per second.
3. What customers would notice, in one sentence.
4. What you expected instead.

After the fix, open the same experiment and start it again. That is the proof.

### Find an old result

Open **Results**. It shows the newest results first.

1. Fill in what you remember: a part of the experiment's name, the result, the environment, who started it, or the days. Press **Enter** or **Tab** after typing.
2. **Show older** adds the next 50. **Show all** removes what you filled in.
3. Click the name to open the run with its charts and steps.

- **Send the list to someone:** copy the address of the page. It contains what you filled in.
- **For Excel:** **Download (CSV)** saves everything that matches, not only what you see. A file holds 10,000 results at most; the page tells you if there are more.
- **From** and **To** are the days on which the run was requested. Both days count.

- **A run that you had is gone?** An administrator may have removed old results. The audit log still says who started it, and when.

**Audit log** works the same way. It answers "Who stopped my run?" or "Who changed this experiment?". Fill in the experiment's name or a person. Nobody can change what is written there.

## When something goes wrong

| What you see | What to do |
|---|---|
| **Waiting** for a long time | Look at the Dashboard. "No agent is connected" means that the part that does the work is off: tell an administrator |
| Your run stands still in the middle, and "No agent is connected" | The part that does the work broke down. In `mesh` the fault itself ends 2 to 3 minutes after its planned end at the latest; in `cluster` it can take about 15 minutes. Tell an administrator. When the part is back, the run ends without a verdict: start it again |
| "lost contact with the server", or a run in one environment ends without a verdict and "No agent is connected" there | The connection to that cluster was cut. The fault is undone by itself. Other environments go on. Start the experiment again when the message is gone; if it stays, tell an administrator |
| "the agent was stopped, for example for an update" | Someone updated the app while your experiment ran. The fault is undone. Start the experiment again |
| "at most …", "exceeds guardrail …" or "not allowed in this environment" | The [safety rules](#safety-rules) don't allow it, perhaps since today. The message names the limit: make the test shorter or smaller, choose another fault, or ask an administrator |
| "must end while environment … is open" | You are outside the [opening hours](#opening-hours), or too close to their end. The message says when you can start |
| "did not start: …" on the page **Schedules** | The text says why. If it says that someone else has to save the schedule, open it with **Change**, look at the experiment, and save |
| "The schedule … uses this experiment" | You wanted to archive it. Change or delete the schedule first |
| "Another run uses this target" | Someone else tests the same service. Wait until their run is done |
| **Skipped** again and again | The system is unhealthy without your test, or the service is [protected](#protected-services): the reason says which. Make a **Dry run**: it shows the numbers of this moment |
| "query returned no data" | The check has nothing to measure, for example because the service gets no requests |
| "Everything is stopped" | Someone pressed **Stop everything**. The red line says who and why |
| "Someone else saved this experiment" | Your changes are still there: open the newest version, or save yours as a copy |
| Extra traffic is refused | It is above the limit, or not allowed in this environment |
| **Needs attention** | Open that page. It says what to repair, and how to undo the fault by hand. Then choose **Retry rollback** |

## For administrators

| Task | Where |
|---|---|
| Add someone, change a role, set a new password, disable an account | **Users** |
| Let a pipeline such as Jenkins start experiments | **Users**, role `pipeline` ([how](#let-a-pipeline-start-experiments)) |
| Change how much extra traffic one experiment may send | **Traffic limits** |
| Add a team, choose its members, give it services | **Teams** |
| Allow shorter runs, fewer targets or fewer faults, or set opening hours | **Safety rules** |
| Allow runs again | **Allow runs again** in the red line at the top |
| See who changed a limit, a rule, a team or an account | **Audit log** |
| Remove results that nobody needs any more | Not in the app: [one command](../README.md#remove-old-runs) |

- **Raise a traffic limit in small steps**, and only with the agreement of whoever runs the servers. A new limit counts for every run that has not started yet, `0` switches extra traffic off, and the hard limit can't be passed.
- **Teams are optional.** As long as no service belongs to a team, nobody has to approve anything. Before you give a service to a team, put at least one engineer into it: otherwise only administrators can approve, and the page warns you. A team can be deleted when it has no members and no services.
- **Safety rules can only get stricter than the settings file.** An empty field means: as in the file, and the text below it says how much that is. To go back, empty the field, or tick the fault again. New rules count for every run that has not started yet. To end an active run, use **Abort** or **Stop everything**.
- **Opening hours:** on the page **Safety rules**, tick **Only at certain hours**, choose the days, the times and the time zone, and save. To close after midnight, enter a time that is not later than the opening time: the page then says "on the next day". If the settings file `chaosctl.yaml` has hours ([how to write them](design.md#72-time-windows)), they can only be changed there. Hours count for administrators too.
- **Messages in Microsoft Teams:** [how to set them up](../README.md#command-line-reference). A test message shows at once whether the address is right. Without them, people see waiting runs only in the app.
- **You can approve for any team** when nobody else is there, but not your own run. You are also asked when the app can't tell whose service an experiment would hit.
- **Before you allow runs again**, make sure that the reason for the stop is gone.
- **If the agent broke down**, start it again: it closes the open runs by itself. Meanwhile the watchdog, a small separate program, repairs what the agent left behind. [Its log](../README.md#addresses-stopping-and-problems) names every fault it removed.
- **Removing old results can't be undone.** Agree with the testers how long they need them, and let them save the list first (**Results**, **Download (CSV)**). With `--dry-run` the command only counts. Runs whose fault may still be active always stay, and the audit log still says who started a removed run.
- **Update the app** when nobody is testing. An active experiment is undone first and ends without a verdict. Whoever has the app open can go on after the update without signing in again.
- Installing the tool, and creating the first administrator: on a computer [README](../README.md#set-it-up-on-your-computer), in a cluster [deploy/README.md](../deploy/README.md), in one more cluster [the same file](../deploy/README.md#one-more-cluster).

### Let a pipeline start experiments

1. On the page **Users**, add an account: a name such as `jenkins`, and the role `pipeline`. It gets no password, because it can't sign in.
2. Choose how long its token works, and press **Create token**. The token is shown **once**: copy it into the secrets of the pipeline. Never put it into a file or a message.
3. If the service belongs to a team, put the account into that team on the page **Teams**. Without that, its runs on this service are refused, because a pipeline can't wait for an approval.
4. Give the developers the address of the app and the [stage to copy](../examples/jenkins/Jenkinsfile).

The page shows until when the token works. **New token** replaces it at once, so change the secret in the pipeline right after it. If a token may have leaked, press **Disable**: it stops working at that moment.
