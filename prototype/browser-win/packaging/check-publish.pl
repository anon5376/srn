# The SDK stores native libraries verbatim in an uncompressed single-file bundle.
use strict;
use warnings;
use Encode qw(decode encode);
use Cwd qw(abs_path);
my ($source, $checkout, $build, $exe, $loader, @other_files) = @ARGV;
open my $dll, '<:raw', $loader or die "Cannot open $loader: $!";
my $native = do { local $/; <$dll> };
length($native) && substr($native, 0, 2) eq 'MZ' or die "Invalid WebView2 loader: $loader\n";
my @roots = ('/' . 'Users/', $ENV{HOME}, $source, $checkout, $build, map { abs_path($_) } ($source, $checkout, $build));
my @private = map { $_, encode('UTF-16LE', decode('UTF-8', $_)) } grep { defined && length } @roots;
my $overlap = length($native);
for (@private) { $overlap = length($_) if length($_) > $overlap; }
for my $file ($exe, grep { $_ ne $exe } @other_files) {
    open my $stream, '<:raw', $file or die "Cannot open $file: $!";
    my ($tail, $found) = ('', 0);
    while (1) {
        my $count = read $stream, my $chunk, 1024 * 1024;
        defined $count or die "Cannot read $file: $!";
        last unless $count;
        my $bytes = $tail . $chunk;
        for (@private) { index($bytes, $_) < 0 or die "Build-machine path in $file\n"; }
        $found ||= index($bytes, $native) >= 0 if $file eq $exe;
        $tail = length($bytes) > $overlap ? substr($bytes, -$overlap) : $bytes;
    }
    die "Published executable is missing the matching WebView2Loader.dll\n" if $file eq $exe && !$found;
}
