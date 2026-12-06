| scenario | v_y | years | S/S0 (block sim) | A1 T8 predicted | match (6 dp) | issued/S0 | burned/S0 | operator receipts/S0 |
|---|---|---|---|---|---|---|---|---|
| low | 0.200 | 1 | 1.015113 | 1.015113 | yes | 0.0222 | 0.0071 | 0.2176 |
| low | 0.200 | 10 | 1.161834 | 1.161834 | yes | 0.2374 | 0.0755 | 2.3304 |
| low | 0.200 | 50 | 2.117000 | 2.117 | yes | 1.6383 | 0.5213 | 16.0848 |
| medium | 0.800 | 1 | 1.000000 | 1.0 | yes | 0.0280 | 0.0280 | 0.8040 |
| medium | 0.800 | 10 | 1.000000 | 1.0 | yes | 0.2800 | 0.2800 | 8.0400 |
| medium | 0.800 | 50 | 1.000000 | 1.0 | yes | 1.4000 | 1.4000 | 40.2000 |
| high | 2.000 | 1 | 0.970446 | 0.970446 | yes | 0.0394 | 0.0690 | 1.9506 |
| high | 2.000 | 10 | 0.740818 | 0.740818 | yes | 0.3456 | 0.6048 | 17.1060 |
| high | 2.000 | 50 | 0.223130 | 0.22313 | yes | 1.0358 | 1.8127 | 51.2734 |
| adoption | 0.068→2.67 | 1 | 1.018346 | - | n/a | 0.0209 | 0.0026 | 0.0922 |
| adoption | 0.068→2.67 | 10 | 1.143073 | - | n/a | 0.2465 | 0.1034 | 3.1115 |
| adoption | 0.068→2.67 | 50 | 0.216916 | - | n/a | 1.3058 | 2.0889 | 59.1990 |

Shrink threshold: supply falls iff annual turnover v_y > eps/(b - alpha + phi) = 0.800
Fake traffic (medium usage, attacker self-settles 0.10*S0 per year for 10 y): S_10 = 1.000000 -> 0.980000 (delta -0.020000 S0); attacker principal loss 0.0200 S0 = (b - alpha) x volume, before fees
All nine A1 T8 entries reproduced to 6 dp: True
