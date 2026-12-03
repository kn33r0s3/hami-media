# Illustrative media-delivery cost model

Status: estimate using LiveKit Cloud prices published on 2 Dec 2026, not a
quote. This is a transparent scenario, not evidence that Hami-media is cheaper.

## Workload assumptions

- 100 concurrent viewers and one publisher.
- Each viewer watches 2 hours per day for 30 days (6,000 viewer-hours).
- One 1.2 Mbps video stream; audio, retransmission, protocol overhead, and
  publisher upload are excluded from the downstream-data calculation.
- No recording, transcoding, ingress, TURN relay, tax, or support charges.
- Decimal data units: 1 GB = 1,000,000,000 bytes and 1 TB = 1,000 GB.

This produces 363,600 participant-minutes (including the publisher) and
approximately 3,240 GB of downstream video:

```text
participant-minutes = (100 viewers + 1 publisher) * 2 h/day * 30 days * 60
                    = 363,600
downstream          = 100 * 6,000 h * (1.2 * 1,000,000 bits/s)
                      * 3,600 s/h / 8 bits/byte / 1,000,000,000 bytes/GB
                    = 3,240 GB
peak downstream     = 100 viewers * 1.2 Mbps
                    = 120 Mbps, before transport overhead
```

## LiveKit Cloud estimate

The public pricing page lists participant-minute and downstream-transfer
allowances and overage rates. Applying the published starting monthly price
plus usage above those allowances:

| Plan | Published allowance | Calculation for this workload | Estimate |
| --- | --- | --- | ---: |
| Build | 100 connections, 5,000 participant-minutes, 50 GB | Exceeds both the 100-connection limit (101 participants) and the included monthly usage; Build usage is capped rather than billed as overage. | Not viable |
| Ship | $50/month; 150,000 participant-minutes; 250 GB; 1,000 connections | `$50 + (363,600 - 150,000) * $0.0005 + (3,240 - 250) * $0.12` | **$515.60/month** |
| Scale | $500/month; 1.5 million participant-minutes; 3 TB; 5,000 connections | `$500 + (3,240 - 3,000) * $0.10` | **$524.00/month** |

For this simplified case, Ship is about $5.16 per peak concurrent viewer-month,
$0.0859 per viewer-hour, or $0.159 per downstream GB, including the plan fee
and the publisher's participant-minutes. Scale is $5.24 per peak concurrent
viewer-month. Actual billing can differ because of rounding, real traffic, plan
changes, additional streams, audio, retransmissions, and other billable
services.

## Hami-media comparison

Hami's corresponding monthly cost is **unknown**. This checkout has no verified
production-safe capacity for this workload and no selected host, network-egress
price, availability target, or operations cost. A 120 Mbps peak and 3.24 TB
monthly downstream requirement can be derived from the assumptions above, but
they are not measured Hami performance or a cloud bill. No cost advantage is
claimed until the same media workload is measured on a specified Hami
deployment and its complete compute, egress, storage, and operating costs are
known.

## Sources

- [LiveKit Cloud pricing](https://livekit.com/pricing) — plan prices,
  participant minutes, connections, downstream transfer, and overage rates.
- [LiveKit Cloud billing](https://docs.livekit.io/deploy/admin/billing/) —
  metering and billing notes.
- [LiveKit quotas and limits](https://docs.livekit.io/deploy/admin/quotas-and-limits/) —
  Build-plan quotas and hard-cap behavior.
